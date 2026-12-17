package web

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	d "cypress/internal/dendrophylax"
)

// fakeD is a small in-memory Dendrophylax: enough of the API for the pages,
// strict about unknown spec fields and If-Match like the real one.
type fakeD struct {
	mu       sync.Mutex
	apps     map[string]*d.Application
	secrets  map[string]map[string]string
	releases map[string][]d.Release
	uploads  map[string][]byte
	puts     int
	status   map[string]*d.RuntimeStatus
	lists    int  // how often all applications were asked for
	down     bool // the list fails
	race     bool // someone else saves first on the next PUT
	socket   string
}

func newFakeD(t *testing.T) *fakeD {
	t.Helper()
	f := &fakeD{
		apps:     map[string]*d.Application{},
		secrets:  map[string]map[string]string{},
		releases: map[string][]d.Release{},
		uploads:  map[string][]byte{},
		socket:   filepath.Join(t.TempDir(), "d.sock"),
	}
	ln, err := net.Listen("unix", f.socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: f.mux()}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return f
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func apiError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": "x", "message": msg}})
}

func (f *fakeD) mux() http.Handler {
	m := http.NewServeMux()
	job := map[string]any{"job": d.Job{ID: "job-1", Kind: "reconcile", Status: "queued"}}
	m.HandleFunc("GET /v1/status", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"status": "ok", "version": "test", "database": "ok", "jobs": map[string]int{"running": 0, "queued": 0}, "management_hostname": "apps.example.com"})
	})
	m.HandleFunc("GET /v1/applications", func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.lists++
		if f.down {
			apiError(w, 503, "the database is at /srv/secret")
			return
		}
		out := []d.AppEntry{}
		for id, a := range f.apps {
			out = append(out, d.AppEntry{Application: *a, Status: f.status[id]})
		}
		writeJSON(w, 200, map[string]any{"applications": out})
	})
	m.HandleFunc("GET /v1/applications/{id}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		a, ok := f.apps[r.PathValue("id")]
		if !ok {
			apiError(w, 404, "no such application")
			return
		}
		writeJSON(w, 200, d.AppEntry{Application: *a})
	})
	m.HandleFunc("PUT /v1/applications/{id}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		var spec d.Spec
		if err := dec.Decode(&spec); err != nil {
			apiError(w, 400, err.Error())
			return
		}
		id := r.PathValue("id")
		if f.race {
			f.race = false
			f.apps[id].CurrentRevision++
		}
		current := int64(0)
		if a, ok := f.apps[id]; ok {
			current = a.CurrentRevision
		}
		if m := r.Header.Get("If-Match"); m != "" && m != `"`+strconv.FormatInt(current, 10)+`"` {
			apiError(w, 412, fmt.Sprintf("the application is at revision %d", current))
			return
		}
		f.puts++
		f.apps[id] = &d.Application{ID: id, CurrentRevision: current + 1, Spec: spec}
		writeJSON(w, 200, job)
	})
	empty := func(key string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, map[string]any{key: []any{}}) }
	}
	m.HandleFunc("GET /v1/applications/{id}/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, d.RuntimeStatus{AppID: r.PathValue("id"), State: "running", Desired: "running", Health: "healthy", Revision: 1, Image: "app:1",
			StartedAt: "2026-12-17T10:00:00Z", MemoryBytes: 12 << 20, CPUPercent: 1.5, RestartCount: 2, Warnings: []string{"a warning"}})
	})
	m.HandleFunc("GET /v1/applications/{id}/revisions", empty("revisions"))
	m.HandleFunc("GET /v1/applications/{id}/jobs", empty("jobs"))
	m.HandleFunc("GET /v1/jobs", empty("jobs"))
	m.HandleFunc("GET /v1/applications/{id}/storage", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, d.Storage{AppID: r.PathValue("id"), HostPath: "/srv/x", Snapshots: []d.Snapshot{}})
	})
	m.HandleFunc("GET /v1/applications/{id}/releases", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		writeJSON(w, 200, map[string]any{"releases": append([]d.Release{}, f.releases[r.PathValue("id")]...)})
	})
	m.HandleFunc("POST /v1/applications/{id}/releases/archive", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		defer f.mu.Unlock()
		id := r.PathValue("id")
		rel := d.Release{ID: fmt.Sprintf("rel-%d", len(f.uploads)+1), AppID: id, Kind: r.URL.Query().Get("kind"), SizeBytes: int64(len(body))}
		f.uploads[rel.ID] = body
		f.releases[id] = append(f.releases[id], rel)
		writeJSON(w, 201, map[string]any{"release": rel})
	})
	m.HandleFunc("GET /v1/applications/{id}/secrets", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		out := []d.SecretInfo{}
		for name := range f.secrets[r.PathValue("id")] {
			out = append(out, d.SecretInfo{Name: name})
		}
		writeJSON(w, 200, map[string]any{"secrets": out})
	})
	m.HandleFunc("PUT /v1/applications/{id}/secrets/{name}", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Value string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		defer f.mu.Unlock()
		id := r.PathValue("id")
		if f.secrets[id] == nil {
			f.secrets[id] = map[string]string{}
		}
		f.secrets[id][r.PathValue("name")] = body.Value
		w.WriteHeader(204)
	})
	m.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		apiError(w, 404, "fake has no "+r.Method+" "+r.URL.Path)
	})
	return m
}

func (f *fakeD) spec(id string) d.Spec {
	f.mu.Lock()
	defer f.mu.Unlock()
	if a, ok := f.apps[id]; ok {
		return a.Spec
	}
	return d.Spec{}
}

func (f *fakeD) seed(id string, spec d.Spec) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.apps[id] = &d.Application{ID: id, CurrentRevision: 1, Spec: spec}
}

func containsAll(t *testing.T, body string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(body, p) {
			t.Fatalf("page is missing %q", p)
		}
	}
}
