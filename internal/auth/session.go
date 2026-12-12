package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

const (
	SessionCookie = "cypress_session"
	CSRFCookie    = "cypress_csrf"
)

// Sessions signs session cookies. A session carries the owner's session
// version, so bumping it (password reset) revokes every session.
type Sessions struct {
	secret   []byte
	secure   bool
	lifetime time.Duration
	now      func() time.Time
}

type sessionPayload struct {
	Version   int64 `json:"v"`
	ExpiresAt int64 `json:"exp"`
}

func NewSessions(secret []byte, secure bool, lifetime time.Duration) (*Sessions, error) {
	if len(secret) < 32 {
		return nil, errors.New("session secret must be at least 32 bytes")
	}
	return &Sessions{secret: secret, secure: secure, lifetime: lifetime, now: time.Now}, nil
}

func (s *Sessions) Set(w http.ResponseWriter, version int64) {
	expires := s.now().Add(s.lifetime)
	body, _ := json.Marshal(sessionPayload{Version: version, ExpiresAt: expires.Unix()})
	http.SetCookie(w, &http.Cookie{
		Name: SessionCookie, Value: s.sign(body), Path: "/", Expires: expires,
		MaxAge: int(s.lifetime.Seconds()), HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteLaxMode,
	})
}

func (s *Sessions) Clear(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: SessionCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteLaxMode,
	})
}

// Version returns the session version of a valid, unexpired session.
func (s *Sessions) Version(r *http.Request) (int64, bool) {
	cookie, err := r.Cookie(SessionCookie)
	if err != nil {
		return 0, false
	}
	body, ok := s.verify(cookie.Value)
	if !ok {
		return 0, false
	}
	var payload sessionPayload
	if json.Unmarshal(body, &payload) != nil || payload.ExpiresAt < s.now().Unix() || payload.Version < 1 {
		return 0, false
	}
	return payload.Version, true
}

// CSRF returns the request's CSRF token, setting a new cookie when missing.
func (s *Sessions) CSRF(w http.ResponseWriter, r *http.Request) string {
	if cookie, err := r.Cookie(CSRFCookie); err == nil && len(cookie.Value) >= 32 && len(cookie.Value) <= 128 {
		return cookie.Value
	}
	token := RandomToken(32)
	http.SetCookie(w, &http.Cookie{
		Name: CSRFCookie, Value: token, Path: "/", MaxAge: 30 * 24 * 3600,
		HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteStrictMode,
	})
	// Make it visible to the rest of this request.
	r.AddCookie(&http.Cookie{Name: CSRFCookie, Value: token})
	return token
}

// ValidCSRF checks the form field (or X-CSRF-Token header) against the cookie.
func (s *Sessions) ValidCSRF(r *http.Request) bool {
	cookie, err := r.Cookie(CSRFCookie)
	if err != nil || len(cookie.Value) < 32 {
		return false
	}
	sent := r.Header.Get("X-CSRF-Token")
	if sent == "" {
		sent = r.PostFormValue("csrf")
	}
	return EqualToken(sent, cookie.Value)
}

func (s *Sessions) sign(body []byte) string {
	encoded := base64.RawURLEncoding.EncodeToString(body)
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(encoded))
	return encoded + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *Sessions) verify(value string) ([]byte, bool) {
	encoded, signature, found := strings.Cut(value, ".")
	if !found {
		return nil, false
	}
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(encoded))
	given, err := base64.RawURLEncoding.DecodeString(signature)
	if err != nil || !hmac.Equal(given, mac.Sum(nil)) {
		return nil, false
	}
	body, err := base64.RawURLEncoding.DecodeString(encoded)
	return body, err == nil
}
