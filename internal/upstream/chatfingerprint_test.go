package upstream

// Chat wire fingerprint tests: the platform gates /messages on the ZCode
// 4.0.0 identity — a 3.16.3 fingerprint gets an empty {"code":0} envelope.
// These pin the wire shape so the fingerprint cannot silently regress.

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"zcode2api/internal/config"
)

func headerSet(t *testing.T, headers [][2]string) map[string]string {
	t.Helper()
	m := map[string]string{}
	for _, kv := range headers {
		if _, dup := m[kv[0]]; dup {
			t.Fatalf("duplicate header %q", kv[0])
		}
		m[kv[0]] = kv[1]
	}
	return m
}

// The chat identity sent on the wire must be ZCode 4.0.0: User-Agent and
// X-ZCode-App-Version carry config.ClientVersion, and the legacy
// "Connection: close" (a 3.16.x tell) must be gone.
func TestChatHeaders_400Fingerprint(t *testing.T) {
	h := headerSet(t, chatRequestHeaders("jwt-x", config.ClientVersion, "mid-x", "qid-x", "tid-x", nil))

	if got, want := h["X-ZCode-App-Version"], "4.0.0"; got != want {
		t.Errorf("X-ZCode-App-Version = %q, want %q", got, want)
	}
	if got, want := h["User-Agent"], "ZCode/4.0.0"+config.ChatUASuffix; got != want {
		t.Errorf("User-Agent = %q, want %q", got, want)
	}
	if v, ok := h["Connection"]; ok {
		t.Errorf("Connection header present (%q): 4.0.0 chat keeps the connection alive", v)
	}
	if got, want := h["X-Client-Timezone"], "Europe/Bucharest"; got != want {
		t.Errorf("X-Client-Timezone = %q, want %q", got, want)
	}
}

// On the wire the request must offer gzip (transport-level Accept-Encoding,
// not a header we set) and must NOT send Connection: close; a gzipped reply
// must arrive at consumers already decoded.
func TestSendChat_400WireFingerprint(t *testing.T) {
	const wantBody = `{"id":"msg_1","type":"message"}`
	var sawAcceptEncoding, sawConnection string
	var sawClose bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAcceptEncoding = r.Header.Get("Accept-Encoding")
		sawConnection = r.Header.Get("Connection")
		sawClose = r.Close
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		if _, err := gz.Write([]byte(wantBody)); err != nil {
			t.Errorf("gzip write: %v", err)
		}
		gz.Close()
		w.Header().Set("Content-Encoding", "gzip")
		w.Write(buf.Bytes())
	}))
	defer srv.Close()

	target, err := url.Parse(srv.URL + "/v1/messages")
	if err != nil {
		t.Fatal(err)
	}
	resp, err := sendChat(context.Background(), nil, target,
		chatRequestHeaders("jwt-x", config.ClientVersion, "mid-x", "qid-x", "tid-x", nil),
		[]byte(`{}`), time.Second)
	if err != nil {
		t.Fatalf("sendChat: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}

	if sawAcceptEncoding != "gzip" {
		t.Errorf("origin saw Accept-Encoding = %q, want \"gzip\" (compression disabled?)", sawAcceptEncoding)
	}
	if sawConnection != "" || sawClose {
		t.Errorf("origin saw Connection = %q close=%v, want keep-alive", sawConnection, sawClose)
	}
	if string(body) != wantBody {
		t.Errorf("body = %q, want transparently decoded %q", body, wantBody)
	}
}
