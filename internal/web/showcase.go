package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	d "cypress/internal/dendrophylax"
)

// Showcased is all that anyone may know about an application, and only once
// the owner has showcased it.
type Showcased struct {
	Name   string `json:"name"`
	Slug   string `json:"slug"`
	URL    string `json:"url,omitempty"`
	Status string `json:"status"` // online, offline or unknown
}

type showcaseAnswer struct {
	CheckedAt    time.Time   `json:"checked_at"`
	Applications []Showcased `json:"applications"`
}

// showcase keeps the last answer for a moment, so that however many ask,
// Dendrophylax is asked rarely.
type showcase struct {
	mu     sync.Mutex
	until  time.Time
	answer showcaseAnswer
	err    error
}

const showcaseFor = 10 * time.Second

func (s *Server) showcased(w http.ResponseWriter, r *http.Request) {
	c := &s.showcase
	c.mu.Lock()
	if time.Now().After(c.until) {
		// Not the visitor's context: the answer is for whoever asks next too.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		apps, err := s.d.Applications(ctx)
		cancel()
		c.answer, c.err = showcaseAnswer{CheckedAt: time.Now().UTC().Truncate(time.Second), Applications: publicly(apps)}, err
		c.until = time.Now().Add(showcaseFor)
		if err != nil {
			s.log.Warn("showcase", "error", err)
		}
	}
	answer, err := c.answer, c.err
	c.mu.Unlock()
	if err != nil {
		s.fail(w, r, http.StatusServiceUnavailable, "the status isn't known right now")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=10")
	_ = json.NewEncoder(w).Encode(answer)
}

// publicly picks the showcased applications and what may be said of them.
// A private one answers nobody, so it isn't mentioned either.
func publicly(apps []d.AppEntry) []Showcased {
	out := []Showcased{}
	for _, app := range apps {
		spec := app.Application.Spec
		if !spec.Showcase || spec.Slug == "" || spec.Desired == "absent" || spec.Visibility == "private" {
			continue
		}
		one := Showcased{Name: spec.Name, Slug: spec.Slug, Status: "unknown"}
		if host := spec.PrimaryDomain(); host != "" {
			one.URL = "https://" + host
		}
		// Online is when Dendrophylax sends visitors there.
		if st := app.Status; st != nil {
			one.Status = "offline"
			if spec.Desired == "running" && st.State == "running" && st.Health != "unhealthy" {
				one.Status = "online"
			}
		}
		out = append(out, one)
	}
	slices.SortFunc(out, func(a, b Showcased) int { return strings.Compare(a.Slug, b.Slug) })
	return out
}

func (s *Server) setShowcase(ctx context.Context, r *http.Request, id string) (string, error) {
	on := form(r, "showcase") == "true"
	err := s.editSpec(ctx, id, func(spec *d.Spec) error {
		if on && spec.Slug == "" {
			return errors.New("give it a slug under settings first; other sites refer to it by that")
		}
		spec.Showcase = on
		return nil
	})
	s.showcase.mu.Lock()
	s.showcase.until = time.Time{}
	s.showcase.mu.Unlock()
	if on {
		return "showcased", err
	}
	return "no longer showcased", err
}
