package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// The public instance answers loopback only (tailscaled's Funnel proxy and
// this machine): a LAN or tailnet address is refused.
func TestPublicOnly(t *testing.T) {
	h := publicOnly(playground, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	for _, c := range []struct {
		addr string
		want int
	}{
		{"127.0.0.1:5000", 200},
		{"[::1]:5000", 200},
		{"192.168.4.20:5000", 403},
		{"100.106.137.79:5000", 403},
		{"8.8.8.8:5000", 403},
		{"garbage", 403},
	} {
		r := newRequest("GET", "/", nil)
		r.RemoteAddr = c.addr
		r.Header.Set("Tailscale-Funnel-Request", "?1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("%s: %d, want %d", c.addr, w.Code, c.want)
		}
	}
}

// -serve refuses an address anything but tailscaled could connect to:
// there, a client could write its own X-Forwarded-For.
func TestLoopbackListen(t *testing.T) {
	for addr, ok := range map[string]bool{
		"127.0.0.1:8485": true, "[::1]:8485": true, "localhost:8485": true,
		":8485": false, "0.0.0.0:8485": false, "192.168.4.132:8485": false, "100.106.137.79:8485": false, "nonsense": false,
	} {
		if err := loopbackListen(addr); (err == nil) != ok {
			t.Errorf("%s: %v, want ok=%v", addr, err, ok)
		}
	}
}

func TestClientKey(t *testing.T) {
	for _, c := range []struct{ xff, remote, want string }{
		{"203.0.113.9", "127.0.0.1:4000", "203.0.113.9"},
		{"2001:db8:1:2:aaaa::1", "127.0.0.1:4000", "2001:db8:1:2::"}, // a /64 is one visitor
		{"2001:db8:1:2:bbbb::7", "127.0.0.1:4000", "2001:db8:1:2::"},
		{"", "127.0.0.1:4000", "127.0.0.1"},
		{"not an ip", "127.0.0.1:4000", "127.0.0.1"},
	} {
		r := newRequest("GET", "/", nil)
		r.RemoteAddr = c.remote
		r.Header.Set("X-Forwarded-For", c.xff)
		if got := clientKey(r); got != c.want {
			t.Errorf("%q from %s: %q, want %q", c.xff, c.remote, got, c.want)
		}
	}
}

func TestLimiter(t *testing.T) {
	now := time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)
	l := newLimiter(3, 5)
	l.now = func() time.Time { return now }
	for i := range 3 {
		if msg, _ := l.allow("a"); msg != "" {
			t.Fatalf("a's question %d refused: %s", i+1, msg)
		}
	}
	msg, retry := l.allow("a")
	if !strings.Contains(msg, "in the last hour") || retry != time.Hour {
		t.Errorf("a's 4th: %q, retry %v", msg, retry)
	}
	if msg, _ := l.allow("b"); msg != "" {
		t.Errorf("b is someone else: %s", msg)
	}
	now = now.Add(61 * time.Minute)
	if msg, _ := l.allow("a"); msg != "" {
		t.Errorf("an hour on, a may ask again: %s", msg)
	}
	// 5 answered today: a 3, b 1, a 1. The day is full for everyone.
	msg, retry = l.allow("c")
	if !strings.Contains(msg, "for today") || retry != 13*time.Hour-time.Minute {
		t.Errorf("past the daily cap: %q, retry %v", msg, retry)
	}
	if got := l.today(); got["answered"] != 5 || got["refused"] != 2 {
		t.Errorf("today: %v, want 5 answered and 2 refused", got)
	}
	now = time.Date(2026, 11, 23, 0, 0, 1, 0, time.UTC)
	if msg, _ := l.allow("c"); msg != "" {
		t.Errorf("a new UTC day: %s", msg)
	}
	if got := l.today(); got["answered"] != 1 || got["refused"] != 0 {
		t.Errorf("a new day's counts: %v", got)
	}
}

// The limiter's memory is bounded: past maxClients, clients with nothing in
// the last hour are dropped.
func TestLimiterSweeps(t *testing.T) {
	now := time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)
	l := newLimiter(10, 1<<30)
	l.now = func() time.Time { return now }
	for i := range maxClients {
		l.allow(string(rune(i)))
	}
	now = now.Add(2 * time.Hour)
	l.allow("late")
	if len(l.hits) != 1 {
		t.Errorf("%d clients held, want 1", len(l.hits))
	}
}

func publicPost(t *testing.T, h http.Handler, xff, question string) *httptest.ResponseRecorder {
	b, _ := json.Marshal(askRequest{Question: question})
	r := newRequest("POST", "/api/ask", bytes.NewReader(b))
	r.RemoteAddr = "127.0.0.1:40000"
	r.Header.Set("Tailscale-Funnel-Request", "?1")
	r.Header.Set("X-Forwarded-For", xff)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// End to end through the handler: Funnel's requests are answered, a visitor
// past the hourly limit gets 429 with Retry-After, another visitor is not
// affected, the log marks the public questions and never keeps the address,
// and the page carries the public footer.
func TestPublicInstance(t *testing.T) {
	s, logPath := testServer(t, "UNSUPPORTED: no")
	s.setLimits(2, 100)
	h := s.handler()
	for i := range 2 {
		if w := publicPost(t, h, "203.0.113.9", "read my pdf"); w.Code != 200 {
			t.Fatalf("question %d: %d %s", i+1, w.Code, w.Body)
		}
	}
	w := publicPost(t, h, "203.0.113.9", "read my pdf")
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Errorf("the 3rd in an hour: %d, Retry-After %q", w.Code, w.Header().Get("Retry-After"))
	}
	if w := publicPost(t, h, "198.51.100.4", "read my pdf"); w.Code != 200 {
		t.Errorf("another visitor: %d", w.Code)
	}
	log, _ := os.ReadFile(logPath)
	if n := strings.Count(string(log), `"question":"read my pdf"`); n != 3 {
		t.Errorf("%d log lines, want 3 (the refused one is not logged):\n%s", n, log)
	}
	if strings.Contains(string(log), "203.0.113") || strings.Contains(string(log), "198.51.100") {
		t.Errorf("the log kept an address:\n%s", log)
	}
	r := newRequest("GET", "/", nil)
	r.RemoteAddr = "127.0.0.1:40000"
	pw := httptest.NewRecorder()
	h.ServeHTTP(pw, r)
	if !bytes.Contains(pw.Body.Bytes(), []byte("This is a public FAQ")) || bytes.Contains(pw.Body.Bytes(), []byte("on this network")) {
		t.Errorf("the public page does not say it is public")
	}
	// A LAN address cannot reach it, even with Funnel's headers.
	b, _ := json.Marshal(askRequest{Question: "hi"})
	lr := newRequest("POST", "/api/ask", bytes.NewReader(b))
	lr.RemoteAddr = "192.168.4.20:5555"
	lr.Header.Set("Tailscale-Funnel-Request", "?1")
	lw := httptest.NewRecorder()
	h.ServeHTTP(lw, lr)
	if lw.Code != http.StatusForbidden {
		t.Errorf("a LAN address on the public instance: %d", lw.Code)
	}
}

// The log moves to .1 past its cap, keeping one old generation.
func TestLogRotates(t *testing.T) {
	s, logPath := testServer(t, "UNSUPPORTED: no")
	s.logMax = 300
	h := s.handler()
	for range 4 {
		if w, _ := post(t, h, askRequest{Question: strings.Repeat("q", 100)}); w.Code != 200 {
			t.Fatal(w.Code)
		}
	}
	cur, err1 := os.Stat(logPath)
	old, err2 := os.Stat(logPath + ".1")
	if err1 != nil || err2 != nil {
		t.Fatalf("%v %v", err1, err2)
	}
	if cur.Size() >= 2*s.logMax || old.Size() < s.logMax {
		t.Errorf("current %d bytes, old %d", cur.Size(), old.Size())
	}
}

// TestQuotaRefusalScript: a terminal over its hourly limit gets 429 and a
// script that says so when run (Ross, 2026-12-01: `curl -sf` left an empty
// answer.sh that ran and said nothing).
func TestQuotaRefusalScript(t *testing.T) {
	s, _ := testServer(t, "UNSUPPORTED: no")
	s.setLimits(1, 100)
	h := s.handler()
	ask := func() *httptest.ResponseRecorder {
		b, _ := json.Marshal(askRequest{Question: "read my pdf"})
		r := newRequest("POST", "/api/ask?format=sh", bytes.NewReader(b))
		r.RemoteAddr = "127.0.0.1:40000"
		r.Header.Set("Tailscale-Funnel-Request", "?1")
		r.Header.Set("X-Forwarded-For", "203.0.113.9")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	ask()
	w := ask()
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("over the limit: %d, Retry-After %q\n%s", w.Code, w.Header().Get("Retry-After"), w.Body)
	}
	runRefusal(t, w.Body.String(), "ssql FAQ: that's 1 questions in the last hour, the most one visitor can ask; try again later")
}
