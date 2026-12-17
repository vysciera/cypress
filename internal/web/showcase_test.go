package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	d "cypress/internal/dendrophylax"
)

func TestShowcaseSaysOnlyWhatItMay(t *testing.T) {
	h := newHarness(t)
	app := func(slug string, showcase bool, change func(*d.Spec)) {
		spec := d.Spec{Name: "The " + slug, Slug: slug, Desired: "running", Visibility: "public", Showcase: showcase, Description: "secret-description",
			Domains:  []d.Domain{{Hostname: slug + ".example.com", Primary: true, Enabled: true}},
			Services: []d.Service{{Name: "web", Routed: true, Env: []d.EnvVar{{Name: "KEY", Value: "secret-value"}}}}}
		if change != nil {
			change(&spec)
		}
		h.fake.seed("app_"+slug, spec)
	}
	app("up", true, nil)
	app("sick", true, nil)
	app("stopping", true, func(s *d.Spec) { s.Desired = "stopped" })
	app("unseen", true, func(s *d.Spec) { s.Domains = nil })
	app("quiet", false, nil)
	app("shut", true, func(s *d.Spec) { s.Visibility = "private" })
	app("gone", true, func(s *d.Spec) { s.Desired = "absent" })
	h.fake.status = map[string]*d.RuntimeStatus{
		"app_up":       {State: "running", Health: "healthy", ContainerID: "secret-container", Error: "secret-error"},
		"app_sick":     {State: "running", Health: "unhealthy"},
		"app_stopping": {State: "running", Health: "healthy"},
		"app_quiet":    {State: "running"},
	}
	// Nobody is signed in; there isn't even an owner.
	code, body, header := h.get("/api/showcase")
	want := `"applications":[{"name":"The sick","slug":"sick","url":"https://sick.example.com","status":"offline"},` +
		`{"name":"The stopping","slug":"stopping","url":"https://stopping.example.com","status":"offline"},` +
		`{"name":"The unseen","slug":"unseen","status":"unknown"},` +
		`{"name":"The up","slug":"up","url":"https://up.example.com","status":"online"}]}`
	if code != http.StatusOK || !strings.HasSuffix(strings.TrimSpace(body), want) {
		t.Fatalf("%d %s", code, body)
	}
	if header.Get("Set-Cookie") != "" {
		t.Error("it sets a cookie")
	}
	for range 20 {
		h.get("/api/showcase")
	}
	if h.fake.lists != 1 {
		t.Errorf("Dendrophylax was asked %d times", h.fake.lists)
	}
}

func TestShowcaseWhenDendrophylaxFails(t *testing.T) {
	h := newHarness(t)
	h.fake.down = true
	if code, body, _ := h.get("/api/showcase"); code != http.StatusServiceUnavailable || strings.Contains(body, "/srv") {
		t.Errorf("%d %s", code, body)
	}
}

func TestShowcaseSwitch(t *testing.T) {
	h := newHarness(t)
	h.register()
	const id = "app_0123456789abcdef01234567"
	h.fake.seed(id, d.Spec{Name: "Gossip", Desired: "running", Visibility: "public", Services: []d.Service{{Name: "web", Routed: true}}})
	page := "/applications/" + id

	if _, to := h.post(page+"/showcase", url.Values{"showcase": {"true"}}, page); !strings.Contains(to, "err=give+it+a+slug") || h.fake.spec(id).Showcase {
		t.Fatalf("without a slug: %s", to)
	}
	h.fake.seed(id, d.Spec{Name: "Gossip", Slug: "gossip", Desired: "running", Visibility: "public", Services: []d.Service{{Name: "web", Routed: true}}})
	if _, body, _ := h.get("/api/showcase"); strings.Contains(body, "gossip") {
		t.Fatal("it is showcased before anyone said so")
	}
	if _, to := h.post(page+"/showcase", url.Values{"showcase": {"true"}}, page); !strings.Contains(to, "msg=showcased") || !h.fake.spec(id).Showcase {
		t.Fatalf("switching it on: %s", to)
	}
	if _, body, _ := h.get("/api/showcase"); !strings.Contains(body, "gossip") { // at once, not when the kept answer is old
		t.Error("it isn't there yet")
	}
	// Every other edit keeps it.
	if _, to := h.post(page+"/state", url.Values{"desired": {"stopped"}}, page); strings.Contains(to, "err=") || !h.fake.spec(id).Showcase {
		t.Errorf("stopping it ended the showcase: %s", to)
	}
	_, body, _ := h.get(page)
	containsAll(t, body, "stop showcasing", "12.0 MiB · 1.5% CPU · 2 restarts")
	_, body, _ = h.get("/dashboard")
	containsAll(t, body, "showcased")
	h.post(page+"/showcase", url.Values{"showcase": {"false"}}, page)
	if _, body, _ := h.get("/api/showcase"); h.fake.spec(id).Showcase || strings.Contains(body, "gossip") {
		t.Error("it is still showcased")
	}
	// Strangers can't reach the switch.
	h.client = newClient()
	if code, _, _ := h.get(page); code != http.StatusSeeOther {
		t.Errorf("a stranger got %d", code)
	}
}

// A browser refuses to send a form whose field is below its minimum.
func TestAnUnsetHealthTimeoutIsBlank(t *testing.T) {
	h := newHarness(t)
	h.register()
	const id = "app_0123456789abcdef01234567"
	h.fake.seed(id, d.Spec{Name: "Gossip", Desired: "running", Health: &d.HealthCheck{Path: "/"}, Services: []d.Service{{Name: "web", Routed: true}}})
	_, body, _ := h.get("/applications/" + id)
	containsAll(t, body, `max="120" value=""`)
}
