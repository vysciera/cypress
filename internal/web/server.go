// Package web is Cypress's interface: server-rendered pages over the
// Dendrophylax API, for the single owner.
package web

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"cypress/internal/auth"
	"cypress/internal/config"
	"cypress/internal/dendrophylax"
	"cypress/internal/owner"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

type Server struct {
	cfg      config.Config
	owners   *owner.Store
	sessions *auth.Sessions
	d        *dendrophylax.Client
	log      *slog.Logger
	pages    map[string]*template.Template
	login    *auth.Limiter
	loginBy  *auth.Limiter
	recovery *auth.Limiter
	register *auth.Limiter
	mux      *http.ServeMux
	showcase showcase
}

func New(cfg config.Config, owners *owner.Store, sessions *auth.Sessions, d *dendrophylax.Client, log *slog.Logger) (*Server, error) {
	s := &Server{
		cfg: cfg, owners: owners, sessions: sessions, d: d, log: log,
		login:    auth.NewLimiter(8, 15*time.Minute),
		loginBy:  auth.NewLimiter(20, 15*time.Minute),
		recovery: auth.NewLimiter(5, 15*time.Minute),
		register: auth.NewLimiter(5, 15*time.Minute),
		mux:      http.NewServeMux(),
	}
	if err := s.parseTemplates(); err != nil {
		return nil, err
	}
	s.routes()
	return s, nil
}

func (s *Server) Handler() http.Handler {
	return s.recoverPanic(s.headers(s.mux))
}

func (s *Server) routes() {
	static, _ := fs.Sub(staticFS, "static")
	s.mux.Handle("GET /static/", http.StripPrefix("/static/", cacheForever(http.FileServerFS(static))))
	s.mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, static, "favicon.ico")
	})
	s.mux.HandleFunc("GET /{$}", s.root)
	s.mux.HandleFunc("GET /api/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	s.mux.HandleFunc("GET /api/readyz", s.ready)

	s.mux.HandleFunc("GET /api/showcase", s.showcased)

	s.mux.HandleFunc("GET /login", s.loginPage)
	s.mux.HandleFunc("POST /login", s.csrf(s.loginSubmit))
	s.mux.HandleFunc("GET /register", s.registerPage)
	s.mux.HandleFunc("POST /register", s.csrf(s.registerSubmit))
	s.mux.HandleFunc("GET /reset", s.resetPage)
	s.mux.HandleFunc("POST /reset", s.csrf(s.resetSubmit))
	s.mux.HandleFunc("POST /logout", s.csrf(s.logout))

	s.mux.HandleFunc("GET /dashboard", s.owner(s.dashboard))
	s.mux.HandleFunc("POST /cleanup", s.owner(s.csrf(s.cleanup)))
	s.mux.HandleFunc("POST /backups", s.owner(s.csrf(s.backup)))
	s.mux.HandleFunc("GET /applications/new", s.owner(s.newApplication))
	s.mux.HandleFunc("POST /applications", s.owner(s.createApplication))
	s.mux.HandleFunc("GET /applications/{id}", s.owner(s.application))
	s.mux.HandleFunc("GET /applications/{id}/logs", s.owner(s.logs))
	s.mux.HandleFunc("GET /applications/{id}/env.txt", s.owner(s.exportEnv))
	s.mux.HandleFunc("POST /applications/{id}/releases/upload", s.owner(s.uploadRelease))
	for action, handler := range s.appActions() {
		s.mux.HandleFunc("POST /applications/{id}/"+action, s.owner(s.csrf(handler)))
	}
	s.mux.HandleFunc("GET /jobs", s.owner(s.jobs))
	s.mux.HandleFunc("GET /jobs/{id}", s.owner(s.job))
	s.mux.HandleFunc("GET /jobs/{id}/events.json", s.owner(s.jobEvents))
	s.mux.HandleFunc("POST /jobs/{id}/cancel", s.owner(s.csrf(s.cancelJob)))
	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		s.fail(w, r, http.StatusNotFound, "not found")
	})
}

func cacheForever(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=86400")
		next.ServeHTTP(w, r)
	})
}

// --- middleware --------------------------------------------------------------

func (s *Server) headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'")
		if s.cfg.CookieSecure {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) recoverPanic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				s.log.Error("panic", "value", v, "path", r.URL.Path)
				http.Error(w, "internal error", http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// owner requires a valid session for the current owner.
func (s *Server) owner(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.currentOwner(r); !ok {
			s.sessions.Clear(w)
			if r.Method == http.MethodGet && !strings.HasSuffix(r.URL.Path, ".json") {
				http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
				return
			}
			s.fail(w, r, http.StatusUnauthorized, "sign in first")
			return
		}
		next(w, r)
	}
}

func (s *Server) csrf(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.sessions.ValidCSRF(r) {
			s.fail(w, r, http.StatusForbidden, "the form expired; reload the page and try again")
			return
		}
		next(w, r)
	}
}

func (s *Server) currentOwner(r *http.Request) (owner.Owner, bool) {
	version, ok := s.sessions.Version(r)
	if !ok {
		return owner.Owner{}, false
	}
	o, err := s.owners.Get()
	if err != nil || o.SessionVersion != version {
		return owner.Owner{}, false
	}
	return o, true
}

// --- rendering ---------------------------------------------------------------

// View is what every page template receives.
type View struct {
	Title string
	CSRF  string
	Owner string
	Msg   string
	Err   string
	Host  string
	Data  any
}

func (s *Server) parseTemplates() error {
	funcs := template.FuncMap{
		"when":     when,
		"ago":      ago,
		"bytes":    humanBytes,
		"short":    func(s string) string { return s[:min(12, len(s))] },
		"join":     strings.Join,
		"upper":    strings.ToUpper,
		"contains": func(list []string, item string) bool { return contains(list, item) },
		"pct":      func(f float64) string { return fmt.Sprintf("%.1f%%", f) },
		"list":     func(items ...string) []string { return items },
	}
	names, err := fs.Glob(templateFS, "templates/*.html")
	if err != nil {
		return err
	}
	s.pages = map[string]*template.Template{}
	for _, name := range names {
		page := strings.TrimSuffix(strings.TrimPrefix(name, "templates/"), ".html")
		if page == "layout" {
			continue
		}
		files := []string{"templates/layout.html", name}
		if page == "root" {
			files = []string{name}
		}
		t, err := template.New(page).Funcs(funcs).ParseFS(templateFS, files...)
		if err != nil {
			return fmt.Errorf("template %s: %w", page, err)
		}
		s.pages[page] = t
	}
	return nil
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, page string, view View) {
	view.CSRF = s.sessions.CSRF(w, r)
	if o, ok := s.currentOwner(r); ok {
		view.Owner = o.Username
	}
	if view.Msg == "" {
		view.Msg = r.URL.Query().Get("msg")
	}
	if view.Err == "" {
		view.Err = r.URL.Query().Get("err")
	}
	t := s.pages[page]
	entry := "layout.html"
	if page == "root" {
		entry = "root.html"
	}
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, entry, view); err != nil {
		s.log.Error("render", "page", page, "error", err)
		http.Error(w, "the page could not be rendered", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, status int, message string) {
	if strings.HasSuffix(r.URL.Path, ".json") || strings.HasPrefix(r.URL.Path, "/api/") {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = fmt.Fprintf(w, "{\"error\":%q}\n", message)
		return
	}
	s.render(w, r, status, "error", View{Title: http.StatusText(status), Err: message})
}

// back redirects to `to` with a message (or an error) shown on arrival.
func back(w http.ResponseWriter, r *http.Request, to string, msg string, err error) {
	q := url.Values{}
	if err != nil {
		q.Set("err", explain(err))
	} else if msg != "" {
		q.Set("msg", msg)
	}
	sep := "?"
	if strings.Contains(to, "?") {
		sep = "&"
	}
	http.Redirect(w, r, to+sep+q.Encode(), http.StatusSeeOther)
}

// explain turns Dendrophylax answers into something worth showing.
func explain(err error) string {
	var d *dendrophylax.Error
	if errors.As(err, &d) && d.Status == http.StatusPreconditionFailed {
		return "the application changed while you were editing it; reload and try again"
	}
	return err.Error()
}

func (s *Server) ctx(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), 30*time.Second)
}

func (s *Server) root(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusOK, "root", View{})
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	w.Header().Set("Content-Type", "application/json")
	if _, err := s.d.Status(ctx); err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = fmt.Fprintf(w, "{\"status\":\"unavailable\",\"error\":%q}\n", err.Error())
		return
	}
	_, _ = w.Write([]byte(`{"status":"ready"}`))
}

// --- small helpers -----------------------------------------------------------

func when(ms int64) string {
	if ms == 0 {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format("2006-01-02 15:04 UTC")
}

func ago(ms int64) string {
	if ms == 0 {
		return ""
	}
	d := time.Since(time.UnixMilli(ms))
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func contains(list []string, item string) bool {
	for _, v := range list {
		if v == item {
			return true
		}
	}
	return false
}
