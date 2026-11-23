package gateway

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"zcode2api/internal/config"
	"zcode2api/internal/store"
	"zcode2api/internal/upstream"
)

// jwtWithSub fabricates a JWT whose payload carries the given sub — enough
// for JWTSub, which reads the claims without verifying the signature. The
// warm loop needs one: an Account whose JWT has no sub gets its activation
// events skipped before billing is ever asked.
func jwtWithSub(sub string) string {
	return "h." + base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"`+sub+`"}`)) + ".s"
}

// gateStub is the Origin for the status-gate tests. It records every request
// under the calling account's JWT — the observable of "the loop ran this
// account" — and offers one plan on the preview face so the claim walk runs
// all the way to a real billing/claim POST.
type gateStub struct {
	mu   sync.Mutex
	hits map[string][]string // account JWT -> "METHOD /path", in order
}

func (st *gateStub) handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		jwt := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		st.mu.Lock()
		if st.hits == nil {
			st.hits = map[string][]string{}
		}
		st.hits[jwt] = append(st.hits[jwt], r.Method+" "+r.URL.Path)
		st.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/billing/preview"):
			// ends_at=1 is long past: the win arms no future hold, so the
			// pass is self-contained and a second tick would still poll.
			_, _ = w.Write([]byte(`{"code":0,"data":{"plans":[{"plan_id":"plan.daily","name":"Daily","priority":1,"ends_at":1}]}}`))
		case strings.HasSuffix(r.URL.Path, "/billing/balance"):
			_, _ = w.Write([]byte(`{"code":0,"data":{"plans":[]}}`))
		case strings.HasSuffix(r.URL.Path, "/billing/claim"):
			_, _ = w.Write([]byte(`{"code":0,"data":{"plan":{"plan_id":"plan.daily"}}}`))
		default: // /marketing/touch (empty deliveries), /event/report, …
			_, _ = w.Write([]byte(`{"code":0,"data":{"deliveries":[]}}`))
		}
	}
}

// calls reports how many of the account's requests ended with the suffix;
// an empty suffix counts every request the account made at all.
func (st *gateStub) calls(jwt, suffix string) int {
	st.mu.Lock()
	defer st.mu.Unlock()
	n := 0
	for _, h := range st.hits[jwt] {
		if strings.HasSuffix(h, suffix) {
			n++
		}
	}
	return n
}

// gateServer builds a Server whose accounts carry the given statuses, in
// jwt order: jwts[i] gets statuses[i].
func gateServer(t *testing.T, stub *gateStub, jwts, statuses []string) *Server {
	t.Helper()
	srv := httptest.NewServer(stub.handler())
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
	for i, jwt := range jwts {
		a, err := db.Add(jwt, "")
		if err != nil {
			t.Fatalf("add account %d: %v", i, err)
		}
		db.SetStatusByID(a.ID, statuses[i])
	}
	return &Server{store: db, up: &upstream.Client{}, autoClaim: true}
}

func statusGateServer(t *testing.T, stub *gateStub) *Server {
	t.Helper()
	return gateServer(t, stub,
		[]string{jwtWithSub("live"), jwtWithSub("lapsed"), jwtWithSub("dead"), jwtWithSub("hidden")},
		[]string{"", "expired", "revoked", "disabled"})
}

// The tick must still work an Account whose plan lapsed: "expired" marks an
// empty-grant billing snapshot, which is exactly the Account the next daily
// gift is for. Reverting the gate to a.Status != "" fails this — the expired
// Account's walk never reaches billing/claim. "revoked" (dead credential)
// and "disabled" (operator-hidden) must still be left alone.
func TestClaimTickProcessesExpiredSkipsOtherMarks(t *testing.T) {
	stub := &gateStub{}
	s := statusGateServer(t, stub)
	accs, err := s.store.Accounts()
	if err != nil {
		t.Fatalf("accounts: %v", err)
	}

	s.claimDueAccounts()

	for _, a := range accs {
		wantProcessed := a.Status == "" || a.Status == "expired"
		if n := stub.calls(a.JWT, "/billing/claim"); (n == 1) != wantProcessed {
			t.Errorf("status %q: %d claim posts, want 1 when processed and 0 when skipped", a.Status, n)
		}
		if !wantProcessed && stub.calls(a.JWT, "") != 0 {
			t.Errorf("status %q: skipped account still touched the origin %d times", a.Status, stub.calls(a.JWT, ""))
		}
	}
}

// The daily warm shares the same gate: an expired Account still fires its
// activation events and earns the warm_last stamp, a revoked or hidden one
// is untouched.
func TestWarmLoopProcessesExpiredSkipsOtherMarks(t *testing.T) {
	stub := &gateStub{}
	s := statusGateServer(t, stub)
	s.autoClaim = false // isolate the warm step: events only, no claim walk
	accs, err := s.store.Accounts()
	if err != nil {
		t.Fatalf("accounts: %v", err)
	}
	today := time.Now().Format("2006-01-02")

	s.warmDueAccounts()

	for _, a := range accs {
		wantProcessed := a.Status == "" || a.Status == "expired"
		if n := stub.calls(a.JWT, "/event/report"); (n == 2) != wantProcessed {
			t.Errorf("status %q: %d event posts, want 2 when processed and 0 when skipped", a.Status, n)
		}
		key := "warm_last_" + strconv.FormatInt(a.ID, 10)
		if got := s.store.Setting(key, ""); (got == today) != wantProcessed {
			t.Errorf("status %q: warm_last=%q, want %q only when processed", a.Status, got, today)
		}
	}
}
