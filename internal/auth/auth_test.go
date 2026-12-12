package auth

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestPasswords(t *testing.T) {
	hash, err := hashWith("correct horse 42", 100_000)
	if err != nil {
		t.Fatal(err)
	}
	if !CheckPassword(hash, "correct horse 42") || CheckPassword(hash, "wrong") {
		t.Fatal("password check")
	}
	if !NeedsRehash(hash) {
		t.Fatal("100k iterations should need a rehash")
	}
	if ValidatePassword("short1") == nil || ValidatePassword("onlyletterslong") == nil || ValidatePassword("letters and 123") != nil {
		t.Fatal("password rules")
	}
}

func TestRecoveryKeys(t *testing.T) {
	key := NewRecoveryKey()
	if !strings.HasPrefix(key, "CY-") {
		t.Fatal(key)
	}
	hash := HashRecoveryKey(key)
	if !CheckRecoveryKey(hash, strings.ToLower(strings.ReplaceAll(key, "-", " "))) || CheckRecoveryKey(hash, NewRecoveryKey()) {
		t.Fatal("recovery key check")
	}
}

func TestSessions(t *testing.T) {
	s, err := NewSessions([]byte(strings.Repeat("k", 32)), true, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.Set(w, 3)
	r := httptest.NewRequest("GET", "/", nil)
	for _, c := range w.Result().Cookies() {
		r.AddCookie(c)
	}
	if v, ok := s.Version(r); !ok || v != 3 {
		t.Fatalf("version %d %v", v, ok)
	}
	other, _ := NewSessions([]byte(strings.Repeat("x", 32)), true, time.Hour)
	if _, ok := other.Version(r); ok {
		t.Fatal("forged session accepted")
	}
	s.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	if _, ok := s.Version(r); ok {
		t.Fatal("expired session accepted")
	}
}

func TestCSRF(t *testing.T) {
	s, _ := NewSessions([]byte(strings.Repeat("k", 32)), false, time.Hour)
	w := httptest.NewRecorder()
	token := s.CSRF(w, httptest.NewRequest("GET", "/", nil))
	post := func(field string) bool {
		r := httptest.NewRequest("POST", "/", strings.NewReader("csrf="+field))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.AddCookie(&http.Cookie{Name: CSRFCookie, Value: token})
		return s.ValidCSRF(r)
	}
	if !post(token) || post("nope") || post("") {
		t.Fatal("csrf check")
	}
}

func TestClientIPBehindCaddy(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("172.16.0.0/12")}
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "172.18.0.2:5000"
	r.Header.Set("X-Forwarded-For", "6.6.6.6, 203.0.113.9")
	if got := ClientIP(r, trusted); got != "203.0.113.9" {
		t.Fatalf("got %s", got)
	}
	// An untrusted peer's header is ignored.
	r.RemoteAddr = "198.51.100.1:5000"
	if got := ClientIP(r, trusted); got != "198.51.100.1" {
		t.Fatalf("got %s", got)
	}
}

func TestLimiter(t *testing.T) {
	l := NewLimiter(2, time.Minute)
	if !l.Allow("a") || !l.Allow("a") || l.Allow("a") || !l.Allow("b") {
		t.Fatal("limits")
	}
	l.now = func() time.Time { return time.Now().Add(2 * time.Minute) }
	if !l.Allow("a") {
		t.Fatal("window reset")
	}
}
