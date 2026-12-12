package web

import (
	"net/http"
	"regexp"
	"strings"

	"cypress/internal/auth"
	"cypress/internal/owner"
)

var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9_]{3,32}$`)

type authPage struct {
	Setup       bool
	SetupClosed bool
	Next        string
	Username    string
	RecoveryKey string
}

// safeNext keeps post-login redirects on this site.
func safeNext(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.Contains(next, "\\") {
		return "/dashboard"
	}
	return next
}

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	if !s.owners.Exists() {
		http.Redirect(w, r, "/register", http.StatusSeeOther)
		return
	}
	if _, ok := s.currentOwner(r); ok {
		http.Redirect(w, r, safeNext(r.URL.Query().Get("next")), http.StatusSeeOther)
		return
	}
	s.render(w, r, http.StatusOK, "login", View{Title: "sign in", Data: authPage{Next: r.URL.Query().Get("next")}})
}

func (s *Server) loginSubmit(w http.ResponseWriter, r *http.Request) {
	username := strings.TrimSpace(r.PostFormValue("username"))
	password := r.PostFormValue("password")
	next := r.PostFormValue("next")
	ip := auth.ClientIP(r, s.cfg.TrustedProxies)
	page := authPage{Next: next, Username: username}
	if !s.login.Allow(ip) || !s.loginBy.Allow(strings.ToLower(username)) {
		s.render(w, r, http.StatusTooManyRequests, "login", View{Title: "sign in", Err: "too many attempts; try again later", Data: page})
		return
	}
	o, err := s.owners.Get()
	if err != nil || !strings.EqualFold(o.Username, username) || !auth.CheckPassword(o.PasswordHash, password) {
		s.render(w, r, http.StatusUnauthorized, "login", View{Title: "sign in", Err: "wrong username or password", Data: page})
		return
	}
	if auth.NeedsRehash(o.PasswordHash) {
		if hash, err := auth.HashPassword(password); err == nil {
			o, _ = s.owners.Update(func(o *owner.Owner) { o.PasswordHash = hash }, false)
		}
	}
	s.sessions.Set(w, o.SessionVersion)
	http.Redirect(w, r, safeNext(next), http.StatusSeeOther)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	s.sessions.Clear(w)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (s *Server) registerPage(w http.ResponseWriter, r *http.Request) {
	if s.owners.Exists() {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	s.render(w, r, http.StatusOK, "register", View{Title: "set up", Data: authPage{Setup: true, SetupClosed: s.cfg.SetupToken == ""}})
}

func (s *Server) registerSubmit(w http.ResponseWriter, r *http.Request) {
	if s.owners.Exists() || s.cfg.SetupToken == "" {
		s.fail(w, r, http.StatusForbidden, "setup is closed")
		return
	}
	username := strings.TrimSpace(r.PostFormValue("username"))
	page := authPage{Setup: true, Username: username}
	fail := func(status int, message string) {
		s.render(w, r, status, "register", View{Title: "set up", Err: message, Data: page})
	}
	if !s.register.Allow(auth.ClientIP(r, s.cfg.TrustedProxies)) {
		fail(http.StatusTooManyRequests, "too many attempts; try again later")
		return
	}
	if !auth.EqualToken(strings.TrimSpace(r.PostFormValue("setup_token")), s.cfg.SetupToken) {
		fail(http.StatusForbidden, "the setup token is wrong")
		return
	}
	if !usernamePattern.MatchString(username) {
		fail(http.StatusUnprocessableEntity, "username must be 3–32 letters, digits or underscores")
		return
	}
	password := r.PostFormValue("password")
	if err := auth.ValidatePassword(password); err != nil {
		fail(http.StatusUnprocessableEntity, err.Error())
		return
	}
	if password != r.PostFormValue("password_confirmation") {
		fail(http.StatusUnprocessableEntity, "the passwords do not match")
		return
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		fail(http.StatusInternalServerError, err.Error())
		return
	}
	key := auth.NewRecoveryKey()
	o, err := s.owners.Create(username, hash, auth.HashRecoveryKey(key))
	if err != nil {
		fail(http.StatusConflict, err.Error())
		return
	}
	s.sessions.Set(w, o.SessionVersion)
	s.render(w, r, http.StatusCreated, "recovery", View{Title: "recovery key", Owner: o.Username, Data: authPage{RecoveryKey: key}})
}

func (s *Server) resetPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusOK, "reset", View{Title: "reset password", Data: authPage{}})
}

// resetSubmit sets a new password with the recovery key, rotates the key,
// and ends every session.
func (s *Server) resetSubmit(w http.ResponseWriter, r *http.Request) {
	username := strings.TrimSpace(r.PostFormValue("username"))
	page := authPage{Username: username}
	fail := func(status int, message string) {
		s.render(w, r, status, "reset", View{Title: "reset password", Err: message, Data: page})
	}
	if !s.recovery.Allow(auth.ClientIP(r, s.cfg.TrustedProxies)) {
		fail(http.StatusTooManyRequests, "too many attempts; try again later")
		return
	}
	o, err := s.owners.Get()
	if err != nil || !strings.EqualFold(o.Username, username) || !auth.CheckRecoveryKey(o.RecoveryKeyHash, r.PostFormValue("recovery_key")) {
		fail(http.StatusUnauthorized, "the username and recovery key do not match")
		return
	}
	password := r.PostFormValue("password")
	if err := auth.ValidatePassword(password); err != nil {
		fail(http.StatusUnprocessableEntity, err.Error())
		return
	}
	if password != r.PostFormValue("password_confirmation") {
		fail(http.StatusUnprocessableEntity, "the passwords do not match")
		return
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		fail(http.StatusInternalServerError, err.Error())
		return
	}
	key := auth.NewRecoveryKey()
	if _, err := s.owners.Update(func(o *owner.Owner) {
		o.PasswordHash = hash
		o.RecoveryKeyHash = auth.HashRecoveryKey(key)
	}, true); err != nil {
		fail(http.StatusInternalServerError, err.Error())
		return
	}
	s.sessions.Clear(w)
	s.render(w, r, http.StatusOK, "recovery", View{Title: "new recovery key", Msg: "password changed; every session was signed out", Data: authPage{RecoveryKey: key}})
}
