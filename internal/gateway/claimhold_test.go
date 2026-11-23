package gateway

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"zcode2api/internal/config"
	"zcode2api/internal/store"
	"zcode2api/internal/upstream"
)

func newHoldServer(t *testing.T) *Server {
	t.Helper()
	db, err := store.OpenStore(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return &Server{store: db}
}

// An automatic win and a manual win must arm the same hold: the tick must not
// keep polling an Account the operator just claimed by hand.
func TestArmClaimHoldIsIdempotentAcrossCallers(t *testing.T) {
	s := newHoldServer(t)
	endsAt := time.Now().Add(48 * time.Hour).Unix()

	s.armClaimHold(1, endsAt)

	got := s.claimHeldUntil(1)
	if got <= time.Now().Unix() {
		t.Fatalf("hold = %d, want a future horizon", got)
	}
	if got > endsAt {
		t.Fatalf("hold = %d exceeded the offered ends_at %d", got, endsAt)
	}
}

// The horizon is capped at a day, so one far-future ends_at cannot switch the
// claim tick off for a whole plan term with no trace.
func TestArmClaimHoldCapsAtADay(t *testing.T) {
	s := newHoldServer(t)
	now := time.Now().Unix()

	s.armClaimHold(1, now+10*365*24*3600)

	got := s.claimHeldUntil(1)
	if max := now + 86400 + 5; got > max {
		t.Fatalf("hold = %d, want it capped near %d", got, max)
	}
	if got <= now {
		t.Fatalf("hold = %d, want the cap to still be in the future", got)
	}
}

// A zero or negative horizon CLEARS the stored one.
//
// Found by review. An earlier success arms the hold; a later pass that reports
// an unfinished offer returns 0. Treating 0 as "nothing to do" would leave the
// old hold armed, so the failed offer stays suppressed until the cap expires —
// the passage of an unfinished offer must be able to take the silence back.
func TestArmClaimHoldClearsOnZeroAndNegative(t *testing.T) {
	s := newHoldServer(t)
	for _, v := range []int64{0, -1, -1794600000} {
		s.armClaimHold(1, time.Now().Add(time.Hour).Unix())
		if s.claimHeldUntil(1) <= time.Now().Unix() {
			t.Fatalf("precondition failed: hold was not armed")
		}
		s.armClaimHold(1, v)
		if got := s.claimHeldUntil(1); got != 0 {
			t.Fatalf("armClaimHold(%d) left hold=%d, want it cleared", v, got)
		}
	}
}

// A corrupt stored value must fail open: the tick asks the Origin rather than
// silently switching claiming off for that Account.
func TestClaimHeldUntilFailsOpenOnGarbage(t *testing.T) {
	s := newHoldServer(t)
	for _, v := range []string{"garbage", "", " 123 ", "9999999999999999999999"} {
		s.store.SetSetting(claimHoldKey(1), v)
		if got := s.claimHeldUntil(1); got != 0 {
			t.Fatalf("stored %q read back as %d, want 0 (fail open)", v, got)
		}
	}
}

// The key is per Account: one Account's hold must not silence another's.
func TestClaimHoldIsPerAccount(t *testing.T) {
	s := newHoldServer(t)
	s.armClaimHold(1, time.Now().Add(time.Hour).Unix())

	if s.claimHeldUntil(2) != 0 {
		t.Fatal("account 2 inherited account 1's hold")
	}
}

// --- the once-a-day no-offer line -----------------------------------------

// claimTickServer points the Origin at a stub, registers accounts, and
// resets the no-offer dedup so each test sees a fresh day.
func claimTickServer(t *testing.T, handler http.HandlerFunc, jwts ...string) (*Server, *bytes.Buffer) {
	t.Helper()
	srv := httptest.NewServer(handler)
	prev := config.OriginBaseURL
	config.OriginBaseURL = srv.URL
	t.Cleanup(func() {
		config.OriginBaseURL = prev
		srv.Close()
	})

	db, err := store.OpenStore(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, jwt := range jwts {
		if _, err := db.Add(jwt, ""); err != nil {
			t.Fatalf("add account: %v", err)
		}
	}

	noOfferLogged.mu.Lock()
	noOfferLogged.day = map[int64]string{}
	noOfferLogged.mu.Unlock()

	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(old) })

	return &Server{store: db, up: &upstream.Client{}, autoClaim: true}, &buf
}

// A pass with nothing offered used to be silent — and a throttled
// marketing/touch was swallowed with it. The tick now says so once per
// account per UTC day, naming each face's state.
func TestClaimTickNoOfferLogsOncePerAccountPerDay(t *testing.T) {
	s, buf := claimTickServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/billing/preview"):
			_, _ = w.Write([]byte(`{"code":0}`))
		case strings.HasSuffix(r.URL.Path, "/marketing/touch"):
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"code":429}`))
		}
	}, "jwt.alpha.account", "jwt.beta.account")

	s.claimDueAccounts()
	s.claimDueAccounts() // same day: the line must NOT repeat

	lines := strings.Count(buf.String(), "no offer")
	if lines != 2 {
		t.Fatalf("%d no-offer lines after two ticks for two accounts, want 2 (one each)\n%s", lines, buf.String())
	}
	for _, want := range []string{"preview: ok-empty", "banner: HTTP 429"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("log %q lacks %q — the line must name each face's state", buf.String(), want)
		}
	}

	// A later day re-emits — simulated by ageing the recorded day.
	accs, _ := s.store.Accounts()
	noOfferLogged.mu.Lock()
	noOfferLogged.day[accs[0].ID] = "1999-01-01"
	noOfferLogged.mu.Unlock()
	buf.Reset()
	s.claimDueAccounts()
	if lines := strings.Count(buf.String(), "no offer"); lines != 1 {
		t.Fatalf("%d no-offer lines on a new day, want 1 (the aged account only)\n%s", lines, buf.String())
	}
	if !strings.Contains(buf.String(), maskJWT(accs[0].JWT)) {
		t.Errorf("re-emitted line is for the wrong account:\n%s", buf.String())
	}
}

// A banner that answers empty is a different report from one that failed.
func TestClaimTickNoOfferDistinguishesBannerEmpty(t *testing.T) {
	s, buf := claimTickServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/billing/preview"):
			_, _ = w.Write([]byte(`{"code":0}`))
		case strings.HasSuffix(r.URL.Path, "/marketing/touch"):
			_, _ = w.Write([]byte(`{"code":0,"data":{"deliveries":[]}}`))
		}
	}, "jwt.alpha.account")

	s.claimDueAccounts()

	out := buf.String()
	if !strings.Contains(out, "banner: ok-empty") {
		t.Errorf("log %q — an empty banner must read ok-empty, not a failure", out)
	}
	if !strings.Contains(out, "no offer") {
		t.Errorf("log %q lacks the no-offer line", out)
	}
}
