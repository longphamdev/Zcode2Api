// warm.go — account warming for freshly added JWTs (site-registered, no
// manager identity): the pool-admission flow
//
//  1. POST /api/v1/event/report ×2 (app_launch, app_daily_active) — NO
//     Authorization; the 16-field body is keyed by device_mid (upstream
//     dedups daily-active by device_mid+date).
//  2. GET  billing/preview → POST billing/claim for EVERY plan the origin
//     itself offers (the offer list is the filter — no name heuristics),
//     priority first, with a freshly minted captcha param; 3007 retries
//     once with a re-minted param, 1003 already-claimed is a success.
//
// No standalone balance call in the sequence; the dashboard quota refresh
// picks the granted state up.
// Events and billing ride the account egress (with a direct retry on
// network failure); the mint is always direct.
package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"

	"zcode2api/internal/config"
	"zcode2api/internal/store"
	"zcode2api/internal/util"
)

// WarmReport is the per-account warming outcome (empty step = ok).
type WarmReport struct {
	Account string `json:"account"`
	Events  string `json:"events,omitempty"`
	Claim   string `json:"claim,omitempty"`
	Plans   string `json:"plans,omitempty"`
}

// BuildActivationEvent — the official sendReport 16-field body, field by field. Language/timezone = a real region pair
// (fingerprint.py _LOCALES), same pair the billing headers declare.
func BuildActivationEvent(element, userID, deviceMid, appVersion string) map[string]any {
	return map[string]any{
		"event_id":           util.GenerateUUID(),
		"client_timezone":    config.ClientTimezone,
		"client_language":    "en-US",
		"element_name":       element,
		"event_region":       "app",
		"event_type":         "view",
		"event_text":         "",
		"event_extra_detail": map[string]any{},
		"user_id":            userID,
		"screen_resolution":  "1920x1080",
		"app_version":        appVersion,
		"device_os_category": config.ClientOSCategory,
		"device_os_version":  config.BillingOSVersion,
		"device_mid":         deviceMid,
		"mac_id":             "",
		"marketing_params":   "{}",
	}
}

var activationElements = []string{"app_launch", "app_daily_active"}

func (c *Client) postEvent(ctx context.Context, jwt, element, userID, mid string) error {
	body, _ := json.Marshal(BuildActivationEvent(element, userID, mid, config.BillingClientVersion))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		config.OriginBaseURL+"/api/v1/event/report", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(body)), nil
	}
	req.Header = billingHeaders(jwt, mid, config.BillingClientVersion)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.egressDo(mid, req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("event %s HTTP %d", element, resp.StatusCode)
	}
	return nil
}

// ClaimOfferedPlans: preview returns the
// plans the ORIGIN itself offers this account — claim every one of them,
// priority first (the offer list IS the filter, no name heuristics).
// Returns the claimed plan names and a joined problem string (both may be
// empty when nothing is offered). The manual dashboard Claim runs exactly
// this (no activation events — those belong to the warm admission flow).
func (c *Client) ClaimOfferedPlans(ctx context.Context, jwt, mid string) (string, string) {
	claimed, problems, _ := c.ClaimOfferedPlansWithHold(ctx, jwt, mid)
	return claimed, problems
}

// ClaimPassReport is one claim pass over both offer faces plus the claim
// walk. Offered reports whether either face offered a plan this pass — the
// distinction the tick needs between "offered but unfinished" (worth a line
// every pass) and "nothing offered" (worth one diagnostic line per day).
// Preview and Banner carry each face's outcome for that line: "offered",
// "ok-empty", or a failure descriptor ("HTTP 429", "code 3001", the
// transport error).
type ClaimPassReport struct {
	Claimed  string
	Problems string
	Hold     int64
	Offered  bool
	Preview  string
	Banner   string
}

// ClaimOfferedPlansWithHold is ClaimOfferedPlans plus the hold horizon: the
// latest ends_at among the plans this account now owns. A campaign that has
// been won does not need polling — the reference client holds until the plan
// window closes, which is what stops an owned Account from costing three
// requests every tick for the whole campaign. Zero means "no horizon known,
// keep the normal cadence".
func (c *Client) ClaimOfferedPlansWithHold(ctx context.Context, jwt, mid string) (string, string, int64) {
	rep := c.ClaimPass(ctx, jwt, mid)
	return rep.Claimed, rep.Problems, rep.Hold
}

// ClaimPass runs the offer-walk and returns the structured report the claim
// tick needs: per-face outcomes in Preview/Banner so a no-offer pass can be
// told apart from a face failure.
func (c *Client) ClaimPass(ctx context.Context, jwt, mid string) ClaimPassReport {
	base := config.OriginBaseURL + "/api/v1/zcode-plan"
	// The preview is one face and the banner is the other. A preview that fails
	// must NOT end the walk: the reference client degrades a 404 to an empty
	// list precisely so the banner is still read, and a campaign is most likely
	// to be banner-only exactly when the preview is dark (pre-launch, or a
	// parameter error). Only when BOTH faces come back empty is there nothing
	// to do.
	rep := ClaimPassReport{Preview: "ok-empty"}
	previewProblem := ""
	status, raw, err := c.getJSON(ctx, http.MethodGet, base+"/billing/preview?app_version="+config.BillingClientVersion+"&platform="+config.ClientPlatform, mid, nil, previewHeaders(jwt, mid))
	var pw struct {
		Code int `json:"code"`
		Data struct {
			Plans []struct {
				PlanID   string `json:"plan_id"`
				Name     string `json:"name"`
				Priority int    `json:"priority"`
				EndsAt   int64  `json:"ends_at"`
			} `json:"plans"`
		} `json:"data"`
	}
	switch {
	case err != nil:
		previewProblem = "preview: " + err.Error()
		rep.Preview = err.Error()
	case status < 200 || status >= 300:
		previewProblem = fmt.Sprintf("preview HTTP %d: %s", status, BodySnip(raw, 120))
		rep.Preview = fmt.Sprintf("HTTP %d", status)
		if code := originJSONCode(raw); code != 0 {
			rep.Preview += fmt.Sprintf(" code %d", code)
		}
	case json.Unmarshal(raw, &pw) != nil:
		previewProblem = "preview: unparseable body"
		rep.Preview = "unparseable body"
	case pw.Code != 0:
		previewProblem = fmt.Sprintf("preview code %d", pw.Code)
		rep.Preview = fmt.Sprintf("code %d", pw.Code)
	}

	// The preview is one of two faces. A campaign may be distributed only on the
	// marketing banner — the weekend campaign measured 2026-11-13 was exactly
	// that, and reading the preview alone reported "nothing offered" while a
	// claimable plan sat on the banner. Merge both, preview first and winning on
	// a shared plan id: it carries the authoritative priority and window.
	var plans []offeredPlan
	for _, p := range pw.Data.Plans {
		if p.PlanID == "" {
			continue
		}
		plans = append(plans, offeredPlan{PlanID: p.PlanID, Name: p.Name, Priority: p.Priority, EndsAt: p.EndsAt})
	}
	if len(plans) > 0 {
		rep.Preview = "offered"
	}
	seen := map[string]bool{}
	for _, p := range plans {
		seen[p.PlanID] = true
	}
	bannerPlans, bannerState := c.marketingPlans(ctx, jwt, mid)
	rep.Banner = bannerState
	for _, p := range bannerPlans {
		if seen[p.PlanID] {
			continue
		}
		seen[p.PlanID] = true
		plans = append(plans, p)
	}
	rep.Offered = len(plans) > 0
	// Neither face offered anything. If the preview was the reason, say so
	// rather than reporting a clean "nothing offered".
	if len(plans) == 0 {
		rep.Problems = previewProblem
		return rep
	}

	sort.SliceStable(plans, func(i, j int) bool { return plans[i].Priority > plans[j].Priority })
	owned := map[string]bool{}
	if q, err := c.Billing(jwt, mid); err == nil {
		for _, id := range q.PlanIDs {
			owned[id] = true
		}
	}
	// rep.Hold is the latest ends_at among plans the account owns when this
	// call returns. An Account that already holds a campaign plan has nothing
	// left to poll for until that plan expires, and polling it anyway costs the
	// Origin three requests per tick per Account for the whole window (the
	// reference client holds until ends_at for exactly this reason).
	var claimed, problems, skipped []string
	for _, p := range plans {
		if owned[strings.ToLower(p.PlanID)] {
			if p.EndsAt > rep.Hold {
				rep.Hold = p.EndsAt
			}
			if p.Name == "" {
				p.Name = p.PlanID
			}
			skipped = append(skipped, p.Name)
			continue
		}
		if err := c.claimPlan(ctx, base, jwt, mid, p.PlanID); err != nil {
			problems = append(problems, err.Error())
			continue
		}
		if p.EndsAt > rep.Hold {
			rep.Hold = p.EndsAt
		}
		if p.Name == "" {
			p.Name = p.PlanID
		}
		claimed = append(claimed, p.Name)
	}
	// An unfinished offer is not a reason to stop polling. Holding on the
	// strength of the plans that DID resolve would silence the retry of a plan
	// that failed — an owned plan A with a long window would suppress the
	// retry of a claimable plan B for up to the cap, which is the opposite of
	// what a limited-quota campaign wants. Any problem clears the horizon.
	if len(problems) > 0 {
		rep.Hold = 0
	}
	rep.Claimed = strings.Join(claimed, ", ")
	rep.Problems = strings.Join(problems, "; ")
	if len(claimed) == 0 && len(problems) == 0 && len(skipped) > 0 {
		rep.Problems = "already have: " + strings.Join(skipped, ", ")
	}
	return rep
}

// claimPlan: captcha → billing/claim; on 3007
// (captcha rejected) retry once with a freshly minted param. 1003
// already-claimed is a success for warming.
func (c *Client) claimPlan(ctx context.Context, base, jwt, mid, planID string) error {
	body, _ := json.Marshal(map[string]string{"plan_id": planID})
	for attempt := 1; attempt <= 2; attempt++ {
		h := billingHeaders(jwt, mid, config.BillingClientVersion)
		if c.Captcha != nil {
			param, region, err := c.Captcha.Solve(ctx)
			if err != nil {
				return fmt.Errorf("claim %s mint: %w", planID, err)
			}
			if param != "" {
				h.Set("X-Aliyun-Captcha-Verify-Param", param)
				if region != "" {
					h.Set("X-Aliyun-Captcha-Verify-Region", region)
				}
			}
		}
		st, raw, err := c.getJSON(ctx, http.MethodPost, base+"/billing/claim", mid, body, h)
		if err != nil {
			return fmt.Errorf("claim %s: %w", planID, err)
		}
		if st != 200 && st != 401 && st != 403 {
			return fmt.Errorf("claim %s HTTP %d: %s", planID, st, BodySnip(raw, 120))
		}
		var cw struct {
			Code int    `json:"code"`
			Msg  string `json:"msg"`
			Data struct {
				Plan *struct {
					PlanID string `json:"plan_id"`
				} `json:"plan"`
			} `json:"data"`
		}
		_ = json.Unmarshal(raw, &cw)
		// 1003 alreadyClaimed is a success: the account has the plan, which is
		// the outcome the caller wants, and no plan document accompanies it.
		// A bare code 0 is different — it is only a successful claim when the
		// Origin says which plan it granted, or there is nothing to distinguish
		// it from a no-op.
		switch {
		case cw.Code == 1003:
			return nil
		case cw.Code == 0 && cw.Data.Plan != nil && cw.Data.Plan.PlanID != "":
			return nil
		case cw.Code == 3007 && attempt == 1:
			continue // fresh captcha retry
		default:
			return fmt.Errorf("claim %s code %d %s", planID, cw.Code, cw.Msg)
		}
	}
	return fmt.Errorf("claim %s: captcha rejected twice", planID)
}

func (c *Client) getJSON(ctx context.Context, method, url, mid string, body []byte, headers http.Header) (int, []byte, error) {
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, rdr)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(body)), nil
		}
	}
	req.Header = headers
	resp, err := c.egressDo(mid, req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, raw, err
}

// WarmAccount runs the warming sequence for one account (pool admission):
// authless activation events → preview → claim of
// every offered plan. No standalone balance call — the dashboard quota
// refresh picks the granted state up afterwards.
func (c *Client) WarmAccount(ctx context.Context, jwt, mid string) WarmReport {
	return c.WarmAccountOpts(ctx, jwt, mid, true)
}

// WarmAccountOpts is WarmAccount with an optional claim step. claim=false
// still fires daily-active events but skips billing/claim (Settings toggle
// while chat is live — mass claim burns MIX lines / 3012's the farm).
func (c *Client) WarmAccountOpts(ctx context.Context, jwt, mid string, claim bool) WarmReport {
	rep := WarmReport{Account: mid}
	userID := store.JWTSub(jwt)
	if userID == "" {
		rep.Events = "JWT has no user_id/sub — events skipped"
	} else {
		for _, el := range activationElements {
			if err := c.postEvent(ctx, jwt, el, userID, mid); err != nil {
				rep.Events = err.Error()
				break
			}
		}
	}
	if rep.Events != "" {
		return rep
	}
	if !claim {
		rep.Plans = "warmed (events ok; claim skipped)"
		return rep
	}
	claimed, problems := c.ClaimOfferedPlans(ctx, jwt, mid)
	switch {
	case claimed != "":
		if problems != "" {
			rep.Claim = problems
		}
		rep.Plans = "warmed (events ok; claimed: " + claimed + ")"
	case problems != "":
		rep.Claim = problems
		rep.Plans = "warmed (events ok; claim: " + problems + ")"
	default:
		rep.Plans = "warmed (events ok; no offered plans)"
	}
	return rep
}
