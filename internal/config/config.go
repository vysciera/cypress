// Package config reads Cypress's settings from CYPRESS_* environment variables.
package config

import (
	"fmt"
	"net/netip"
	"os"
	"strings"
	"time"
)

type Config struct {
	// Address to listen on (the Caddy container reaches it as cypress:8080).
	Addr string
	// Holds owner.json and session.key.
	DataDir string
	// Dendrophylax's API socket.
	DendrophylaxSocket string
	// Required to register the owner while none exists.
	SetupToken string
	// Overrides the generated session key file.
	SessionSecret   string
	SessionLifetime time.Duration
	// Secure cookies; off only for local development over plain HTTP.
	CookieSecure bool
	// Peers whose X-Forwarded-For is believed (Caddy on the Docker network).
	TrustedProxies []netip.Prefix
	MaxUploadBytes int64
}

func Load() (Config, error) {
	c := Config{
		Addr:               envOrDefault("CYPRESS_ADDR", ":8080"),
		DataDir:            envOrDefault("CYPRESS_DATA_DIR", "/data"),
		DendrophylaxSocket: envOrDefault("DENDROPHYLAX_SOCKET", "/run/dendrophylax/dendrophylax.sock"),
		SetupToken:         strings.TrimSpace(os.Getenv("CYPRESS_SETUP_TOKEN")),
		SessionSecret:      os.Getenv("CYPRESS_SESSION_SECRET"),
		CookieSecure:       envOrDefault("CYPRESS_COOKIE_SECURE", "true") != "false",
		MaxUploadBytes:     256 << 20,
	}
	lifetime, err := time.ParseDuration(envOrDefault("CYPRESS_SESSION_DURATION", "720h"))
	if err != nil || lifetime < time.Hour {
		return c, fmt.Errorf("CYPRESS_SESSION_DURATION must be a duration of at least 1h")
	}
	c.SessionLifetime = lifetime
	proxies := envOrDefault("CYPRESS_TRUSTED_PROXIES", "127.0.0.0/8,::1/128,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16")
	for _, item := range strings.Split(proxies, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(item)
		if err != nil {
			return c, fmt.Errorf("CYPRESS_TRUSTED_PROXIES: %w", err)
		}
		c.TrustedProxies = append(c.TrustedProxies, prefix.Masked())
	}
	if c.SetupToken != "" && len(c.SetupToken) < 24 {
		return c, fmt.Errorf("CYPRESS_SETUP_TOKEN must be at least 24 characters")
	}
	return c, nil
}

func envOrDefault(key, fallback string) string {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	return value
}
