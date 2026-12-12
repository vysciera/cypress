package web

import (
	"bytes"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"cypress/internal/auth"
	"cypress/internal/config"
	d "cypress/internal/dendrophylax"
	"cypress/internal/owner"
)

const (
	setupToken = "setup-token-for-tests-0123456789"
	password   = "correct horse battery 42"
)

type harness struct {
	t      *testing.T
	fake   *fakeD
	srv    *httptest.Server
	client *http.Client
	owners *owner.Store
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	fake := newFakeD(t)
	dir := t.TempDir()
	cfg := config.Config{
		DataDir:            dir,
		DendrophylaxSocket: fake.socket,
		SetupToken:         setupToken,
		SessionLifetime:    time.Hour,
		MaxUploadBytes:     1 << 20,
	}
	owners, err := owner.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	sessions, err := auth.NewSessions(bytes.Repeat([]byte("k"), 32), false, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	server, err := New(cfg, owners, sessions, d.New(fake.socket), log)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(server.Handler())
	t.Cleanup(srv.Close)
	return &harness{t: t, fake: fake, srv: srv, client: newClient(), owners: owners}
}

func newClient() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (h *harness) get(path string) (int, string, http.Header) {
	h.t.Helper()
	resp, err := h.client.Get(h.srv.URL + path)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body), resp.Header
}

var csrfField = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

// csrf loads a page and returns the token its forms carry.
func (h *harness) csrf(page string) string {
	h.t.Helper()
	_, body, _ := h.get(page)
	m := csrfField.FindStringSubmatch(body)
	if m == nil {
		h.t.Fatalf("%s has no csrf field", page)
	}
	return m[1]
}

// post submits a form; with token "" it takes one from the page first.
func (h *harness) post(path string, fields url.Values, from string) (int, string) {
	h.t.Helper()
	if fields.Get("csrf") == "" {
		fields.Set("csrf", h.csrf(from))
	}
	resp, err := h.client.PostForm(h.srv.URL+path, fields)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header.Get("Location") + string(body)
}

func (h *harness) register() string {
	h.t.Helper()
	status, body := h.post("/register", url.Values{
		"username": {"owner"}, "password": {password}, "password_confirmation": {password}, "setup_token": {setupToken},
	}, "/register")
	if status/100 != 2 || !strings.Contains(body, "CY-") {
		h.t.Fatalf("register: %d %s", status, body)
	}
	return regexp.MustCompile(`CY-[A-Z0-9-]+`).FindString(body)
}

func TestRegistrationNeedsTheSetupToken(t *testing.T) {
	h := newHarness(t)
	if status, _, _ := h.get("/login"); status != http.StatusSeeOther {
		t.Fatalf("login before an owner exists should send to register, got %d", status)
	}
	status, body := h.post("/register", url.Values{
		"username": {"owner"}, "password": {password}, "password_confirmation": {password}, "setup_token": {"wrong-token-wrong-token-wrong"},
	}, "/register")
	if status/100 == 2 && strings.Contains(body, "CY-") || h.owners.Exists() {
		t.Fatal("registered with a wrong setup token")
	}
	h.register()
	other := *h
	other.client = newClient()
	if _, body, _ := other.get("/register"); strings.Contains(body, "setup_token") {
		t.Fatal("a second registration is offered")
	}
	if status, _ := other.post("/register", url.Values{
		"username": {"second"}, "password": {password}, "password_confirmation": {password}, "setup_token": {setupToken},
	}, "/login"); status/100 == 2 {
		t.Fatal("a second owner registered")
	}
	if o, _ := h.owners.Get(); o.Username != "owner" {
		t.Fatalf("owner is now %q", o.Username)
	}
}

func TestSignInOutAndPagesNeedOwner(t *testing.T) {
	h := newHarness(t)
	if status, _, header := h.get("/dashboard"); status != http.StatusSeeOther || !strings.HasPrefix(header.Get("Location"), "/login") {
		t.Fatalf("dashboard without a session: %d %s", status, header.Get("Location"))
	}
	h.register()
	status, body, _ := h.get("/dashboard")
	if status != http.StatusOK {
		t.Fatalf("dashboard after register: %d %s", status, body)
	}
	if status, _ := h.post("/logout", url.Values{}, "/dashboard"); status != http.StatusSeeOther {
		t.Fatalf("logout: %d", status)
	}
	if status, _, _ := h.get("/dashboard"); status != http.StatusSeeOther {
		t.Fatal("still signed in after logout")
	}
	if status, _ := h.post("/login", url.Values{"username": {"owner"}, "password": {"nope nope nope 1"}}, "/login"); status != http.StatusUnauthorized {
		t.Fatalf("wrong password: %d", status)
	}
	if status, loc := h.post("/login", url.Values{"username": {"Owner"}, "password": {password}, "next": {"//evil.example"}}, "/login"); status != http.StatusSeeOther || !strings.HasPrefix(loc, "/dashboard") {
		t.Fatalf("login: %d %s", status, loc)
	}
}

func TestPostsWithoutCSRFAreRefused(t *testing.T) {
	h := newHarness(t)
	h.register()
	h.fake.seed("app1", d.Spec{Name: "one", Desired: "running", Services: []d.Service{{Name: "web", Routed: true}}})
	resp, err := h.client.PostForm(h.srv.URL+"/applications/app1/state", url.Values{"desired": {"stopped"}, "csrf": {"forged"}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || h.fake.puts != 0 {
		t.Fatalf("forged post: %d, %d puts", resp.StatusCode, h.fake.puts)
	}
}

func TestRecoveryKeyResetsPasswordAndRevokesSessions(t *testing.T) {
	h := newHarness(t)
	key := h.register()
	other := newClient()
	h2 := *h
	h2.client = other
	newPassword := "another good pass 77"
	status, body := h2.post("/reset", url.Values{
		"username": {"owner"}, "recovery_key": {key}, "password": {newPassword}, "password_confirmation": {newPassword},
	}, "/reset")
	if status/100 != 2 || !strings.Contains(body, "CY-") || strings.Contains(body, key) {
		t.Fatalf("reset: %d %s", status, body)
	}
	if status, _, _ := h.get("/dashboard"); status != http.StatusSeeOther {
		t.Fatal("old session survived a reset")
	}
	if status, _ := h2.post("/reset", url.Values{
		"username": {"owner"}, "recovery_key": {key}, "password": {newPassword}, "password_confirmation": {newPassword},
	}, "/reset"); status/100 == 2 {
		t.Fatal("recovery key worked twice")
	}
}

func seededApp(h *harness) {
	h.fake.seed("app1", d.Spec{
		Name: "notes", Slug: "notes", Release: "rel-0", Desired: "running", Visibility: "public",
		Domains:  []d.Domain{{Hostname: "notes.example.com", Primary: true, Enabled: true}},
		Services: []d.Service{{Name: "web", Routed: true, PersistentPath: "/data", Env: []d.EnvVar{{Name: "MODE", Value: "prod"}}}},
	})
}

func TestApplicationPageRenders(t *testing.T) {
	h := newHarness(t)
	h.register()
	seededApp(h)
	status, body, _ := h.get("/applications/app1")
	if status != http.StatusOK {
		t.Fatalf("app page: %d %s", status, body)
	}
	containsAll(t, body, "notes.example.com", "MODE", `value="unlisted"`, `<option value="public" selected>`)
	status, body, _ = h.get("/dashboard")
	if status != http.StatusOK || !strings.Contains(body, "notes") {
		t.Fatalf("dashboard: %d", status)
	}
}

func TestEditsSendIfMatchAndReportConflicts(t *testing.T) {
	h := newHarness(t)
	h.register()
	seededApp(h)
	status, loc := h.post("/applications/app1/domains/add", url.Values{"hostname": {"www.notes.example.com"}}, "/applications/app1")
	if status != http.StatusSeeOther || strings.Contains(loc, "err=") {
		t.Fatalf("add domain: %d %s", status, loc)
	}
	if got := h.fake.spec("app1").Domains; len(got) != 2 || got[1].Hostname != "www.notes.example.com" || !got[1].Enabled {
		t.Fatalf("domains after add: %+v", got)
	}
	h.fake.race = true
	_, loc = h.post("/applications/app1/env/set", url.Values{"name": {"LEVEL"}, "value": {"3"}}, "/applications/app1")
	if !strings.Contains(loc, "err=") || !strings.Contains(loc, "changed+while") {
		t.Fatalf("conflict not reported: %s", loc)
	}
	for _, v := range h.fake.spec("app1").Services[0].Env {
		if v.Name == "LEVEL" {
			t.Fatal("conflicting edit was saved")
		}
	}
}

func TestEnvImportSplitsSecrets(t *testing.T) {
	h := newHarness(t)
	h.register()
	seededApp(h)
	content := "# comment\nexport MODE=staging\nDATABASE_PASSWORD=\"s3cr3t value\"\nPORT=8080\n"
	_, loc := h.post("/applications/app1/env/import", url.Values{"content": {content}, "classify": {"on"}}, "/applications/app1")
	if strings.Contains(loc, "err=") {
		t.Fatalf("import: %s", loc)
	}
	service := h.fake.spec("app1").Services[0]
	env := map[string]string{}
	for _, v := range service.Env {
		env[v.Name] = v.Value
	}
	if env["MODE"] != "staging" || env["PORT"] != "8080" {
		t.Fatalf("env after import: %v", env)
	}
	if _, plain := env["DATABASE_PASSWORD"]; plain || !contains(service.SecretEnv, "DATABASE_PASSWORD") {
		t.Fatalf("password not stored as a secret: %+v", service)
	}
	if h.fake.secrets["app1"]["DATABASE_PASSWORD"] != "s3cr3t value" {
		t.Fatalf("secret value: %q", h.fake.secrets["app1"]["DATABASE_PASSWORD"])
	}
	_, body, _ := h.get("/applications/app1/env.txt")
	if strings.Contains(body, "s3cr3t") || !strings.Contains(body, "MODE=staging") {
		t.Fatalf("export: %s", body)
	}
}

func (h *harness) multipart(path, csrf string, fields [][2]string, file []byte) (int, string) {
	h.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if csrf != "" {
		_ = mw.WriteField("csrf", csrf)
	}
	for _, f := range fields {
		_ = mw.WriteField(f[0], f[1])
	}
	if file != nil {
		part, _ := mw.CreateFormFile("file", "site.zip")
		_, _ = part.Write(file)
	}
	mw.Close()
	resp, err := h.client.Post(h.srv.URL+path, mw.FormDataContentType(), &buf)
	if err != nil {
		h.t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode, resp.Header.Get("Location")
}

func TestCreateFromUploadForwardsTheArchive(t *testing.T) {
	h := newHarness(t)
	h.register()
	zip := []byte("PK\x03\x04 pretend archive")
	fields := [][2]string{{"name", "Site"}, {"slug", "site"}, {"kind", "static"}, {"domain", "site.example.com"}, {"start", "on"}}

	if _, loc := h.multipart("/applications", "", fields, zip); !strings.Contains(loc, "err=") || len(h.fake.uploads) != 0 {
		t.Fatalf("upload without csrf was accepted: %s", loc)
	}
	status, loc := h.multipart("/applications", h.csrf("/applications/new"), fields, zip)
	if status != http.StatusSeeOther || strings.Contains(loc, "err=") {
		t.Fatalf("create: %d %s", status, loc)
	}
	id := strings.TrimPrefix(strings.SplitN(loc, "?", 2)[0], "/applications/")
	spec := h.fake.spec(id)
	if spec.Name != "Site" || spec.Release != "rel-1" || spec.PrimaryDomain() != "site.example.com" || spec.Desired != "running" {
		t.Fatalf("spec: %+v", spec)
	}
	if !bytes.Equal(h.fake.uploads["rel-1"], zip) {
		t.Fatal("archive bytes changed on the way")
	}
	if spec.Services[0].PersistentPath != "" {
		t.Fatal("static site got a persistent path")
	}
}

func TestReadyReflectsDendrophylax(t *testing.T) {
	h := newHarness(t)
	if status, body, _ := h.get("/api/readyz"); status != http.StatusOK {
		t.Fatalf("readyz: %d %s", status, body)
	}
	if status, _, header := h.get("/api/healthz"); status != http.StatusOK || header.Get("Content-Security-Policy") == "" {
		t.Fatal("healthz or headers")
	}
}

func TestLimitsAreSavedAndKeptByOtherEdits(t *testing.T) {
	h := newHarness(t)
	h.register()
	seededApp(h)
	h.fake.mu.Lock()
	h.fake.releases["app1"] = []d.Release{{ID: "rel-0", AppID: "app1", Kind: "image"}}
	h.fake.mu.Unlock()
	_, loc := h.post("/applications/app1/limits", url.Values{
		"memory_mb": {"1536"}, "cpu_percent": {"200"}, "tmp_mb": {""}, "stop_timeout_seconds": {"45"},
		"snapshot_exclude": {"backups\n/tmp/\n\nbackups"},
	}, "/applications/app1")
	if strings.Contains(loc, "err=") {
		t.Fatalf("limits: %s", loc)
	}
	service := h.fake.spec("app1").Services[0]
	if service.Limits == nil || *service.Limits.MemoryMB != 1536 || *service.Limits.StopTimeoutSeconds != 45 || service.Limits.TmpMB != nil {
		t.Fatalf("limits: %+v", service.Limits)
	}
	if strings.Join(service.SnapshotExclude, ",") != "backups,tmp" {
		t.Fatalf("exclude: %v", service.SnapshotExclude)
	}
	_, body, _ := h.get("/applications/app1")
	containsAll(t, body, `name="memory_mb" type="number" min="64" max="65536" value="1536"`, "backups\ntmp</textarea>")

	// An unrelated edit keeps them.
	h.post("/applications/app1/env/set", url.Values{"name": {"LEVEL"}, "value": {"3"}}, "/applications/app1")
	if got := h.fake.spec("app1").Services[0]; got.Limits == nil || len(got.SnapshotExclude) != 2 {
		t.Fatalf("limits lost on an env edit: %+v", got)
	}

	// Blank fields clear them.
	h.post("/applications/app1/limits", url.Values{"memory_mb": {""}}, "/applications/app1")
	if got := h.fake.spec("app1").Services[0]; got.Limits != nil || got.SnapshotExclude != nil {
		t.Fatalf("not cleared: %+v", got)
	}
	if _, loc := h.post("/applications/app1/limits", url.Values{"memory_mb": {"lots"}}, "/applications/app1"); !strings.Contains(loc, "err=") {
		t.Fatal("a bad number was accepted")
	}
}
