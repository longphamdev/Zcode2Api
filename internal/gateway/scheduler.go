package gateway

// scheduler.go — background keep-alive jobs:
//   - daily warm: every hour, warm accounts not yet warmed today (the
//     upstream dedups daily-active by device_mid+date, so re-sending is the
//     official client shape);
//   - quota monitor: periodic billing refresh (QUOTA_REFRESH_MIN, 0=off) so
//     the dashboard and dead-marks stay fresh without pressing Refresh.

import (
	"context"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"
)

// startSchedulers launches the background loops (idempotent, guarded).
func (s *Server) startSchedulers() {
	s.warmOnce.Do(func() {
		go s.dailyWarmLoop()
		go s.claimTickLoop()
	})
	if s.quotaRefreshMin > 0 {
		s.quotaOnce.Do(func() {
			go s.quotaMonitorLoop()
		})
	}
	s.precheckOnce.Do(func() {
		go s.chatPrecheckLoop()
	})
}

func (s *Server) dailyWarmLoop() {
	for {
		s.warmDueAccounts()
		time.Sleep(time.Hour)
	}
}

func (s *Server) claimTickLoop() {
	for {
		time.Sleep(claimTick)
		s.claimDueAccounts()
	}
}

// claimTick is how often the claim step is retried for an account that has
// already been warmed today. Campaigns are first-come-first-served and quota
// limited, so a daily gate loses the race outright: the reference client polls
// every five minutes. The warm (activation events) gate stays daily — the
// Origin dedups those by device_mid+date — but claiming is cheap and idempotent
// (an owned plan is skipped), so it can ride a much shorter beat.
const claimTick = 5 * time.Minute

// claimDueAccounts runs only the claim step, for accounts warmed today. The
// warm date gate is deliberately not consulted here.
func (s *Server) claimDueAccounts() {
	s.mu.Lock()
	claim := s.autoClaim
	s.mu.Unlock()
	if !claim {
		return
	}
	accs, err := s.store.Accounts()
	if err != nil {
		return
	}
	now := time.Now().Unix()
	for _, a := range accs {
		if !giftSchedulable(a.Status) {
			continue
		}
		// A campaign already won needs no polling until its window closes.
		// Without this the tick keeps asking the Origin for an Account that
		// holds the plan — three requests every five minutes, all day, to be
		// told "already have".
		if s.claimHeldUntil(a.ID) > now {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		rep := s.up.ClaimPass(ctx, a.JWT, a.DeviceMid)
		cancel()
		s.armClaimHold(a.ID, rep.Hold)
		switch {
		case !rep.Offered:
			// Nothing offered — a quiet tick, but not a silent one: one
			// line per account per UTC day carries both faces' states so a
			// dead banner (e.g. HTTP 429) is not mistaken for an empty
			// campaign, and a throttled preview stops spamming every pass.
			logNoOfferOnce(a.ID, a.JWT, rep.Preview, rep.Banner)
		case rep.Claimed != "" || (rep.Problems != "" && !strings.HasPrefix(rep.Problems, "already have:")):
			log.Printf("[claim-tick] %s claimed=%q problems=%q hold=%d", maskJWT(a.JWT), rep.Claimed, rep.Problems, rep.Hold)
		}
	}
}

// noOfferLogged dedups the no-offer line: account id → the UTC day it last
// emitted. In-memory by design — a restart simply lets the line print once
// more. (Package-level, not a Server field, because Server's struct lives
// in pool.go.)
var noOfferLogged = struct {
	mu  sync.Mutex
	day map[int64]string
}{day: map[int64]string{}}

// logNoOfferOnce emits the once-per-account-per-UTC-day line for a pass that
// offered nothing: which face answered empty and which failed.
func logNoOfferOnce(id int64, jwt, preview, banner string) {
	today := time.Now().UTC().Format("2006-01-02")
	noOfferLogged.mu.Lock()
	defer noOfferLogged.mu.Unlock()
	if noOfferLogged.day[id] == today {
		return
	}
	noOfferLogged.day[id] = today
	log.Printf("[claim-tick] %s no offer (preview: %s, banner: %s)", maskJWT(jwt), preview, banner)
}

// warmDueAccounts warms every account whose last warm date is not today.
func (s *Server) warmDueAccounts() {
	accs, err := s.store.Accounts()
	if err != nil {
		return
	}
	today := time.Now().Format("2006-01-02")
	for _, a := range accs {
		if !giftSchedulable(a.Status) {
			continue
		}
		// per-account date stored in settings: warm_last_<id>
		if s.store.Setting("warm_last_"+strconv.FormatInt(a.ID, 10), "") == today {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		s.mu.Lock()
		claim := s.autoClaim
		s.mu.Unlock()
		rep := s.up.WarmAccountOpts(ctx, a.JWT, a.DeviceMid, claim)
		cancel()
		s.store.SetSetting("warm_last_"+strconv.FormatInt(a.ID, 10), today)
		log.Printf("[warm-daily] %s %s", maskJWT(a.JWT), rep.Plans)
	}
}

func (s *Server) quotaMonitorLoop() {
	interval := time.Duration(s.quotaRefreshMin) * time.Minute
	for {
		time.Sleep(interval)
		checked, dropped := s.refreshAllBilling()
		if checked > 0 || dropped > 0 {
			log.Printf("[quota-monitor] checked=%d expired=%d", checked, dropped)
		}
	}
}

// giftSchedulable is the one status gate the claim tick and the daily warm
// share. "expired" only records that the last billing snapshot was an empty
// grant — the plan lapsed, which is exactly the Account the next daily gift
// is for — so both loops keep working it. "revoked" is a dead credential
// (HTTP 401) and every other mark (e.g. "disabled") is an operator or
// monitor decision the loops keep honouring. Chat serving is unaffected:
// accountEligibility still benches every non-empty status.
func giftSchedulable(status string) bool {
	return status == "" || status == "expired"
}

// claimHoldKey is the settings key holding an Account's claim horizon.
func claimHoldKey(id int64) string { return "claim_hold_" + strconv.FormatInt(id, 10) }

// claimHeldUntil reports the horizon already stored for an Account (0 when
// none). An unparseable or absent value reads as 0 — a bad setting must fail
// open and let the tick ask, never silently switch claiming off.
func (s *Server) claimHeldUntil(id int64) int64 {
	until, err := strconv.ParseInt(s.store.Setting(claimHoldKey(id), "0"), 10, 64)
	if err != nil {
		return 0
	}
	return until
}

// armClaimHold stores the horizon a claim pass reported, capped.
//
// The cap is deliberately unlike the reference client, whose success hold is
// the raw ends_at so a long plan stops its poll for the whole term. Here one
// far-future ends_at would switch the claim tick off for every future campaign
// with no trace. A day still removes the 288-poll-a-day waste and re-asks soon
// enough to catch a new campaign.
//
// Both the tick and the manual claim call this: a hand-won campaign must
// silence the tick exactly like an automatic one.
//
// A zero or negative horizon CLEARS any stored one rather than being ignored: a
// pass that reported an unfinished offer must take back the silence an earlier
// success armed, otherwise a failed retry stays suppressed until the old cap
// expires.
func (s *Server) armClaimHold(id int64, hold int64) {
	if hold <= 0 {
		s.store.SetSetting(claimHoldKey(id), "0")
		return
	}
	now := time.Now().Unix()
	if maxHold := now + int64((24 * time.Hour).Seconds()); hold > maxHold {
		hold = maxHold
	}
	s.store.SetSetting(claimHoldKey(id), strconv.FormatInt(hold, 10))
}
