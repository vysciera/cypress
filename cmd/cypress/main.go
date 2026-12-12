// Cypress is the owner's interface to Dendrophylax.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"cypress/internal/auth"
	"cypress/internal/config"
	"cypress/internal/dendrophylax"
	"cypress/internal/owner"
	"cypress/internal/web"
)

var version = "0.1.0"

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if len(os.Args) > 1 && os.Args[1] == "version" {
		os.Stdout.WriteString("cypress " + version + "\n")
		return
	}
	if err := run(log); err != nil {
		log.Error("cypress stopped", "error", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	owners, err := owner.Open(cfg.DataDir)
	if err != nil {
		return err
	}
	secret := []byte(cfg.SessionSecret)
	if len(secret) < 32 {
		secret, err = owner.SessionKey(cfg.DataDir, func(b []byte) error { _, err := rand.Read(b); return err })
		if err != nil {
			return err
		}
	}
	sessions, err := auth.NewSessions(secret, cfg.CookieSecure, cfg.SessionLifetime)
	if err != nil {
		return err
	}
	if !owners.Exists() && cfg.SetupToken == "" {
		log.Warn("no owner yet and CYPRESS_SETUP_TOKEN is unset: registration is closed")
	}
	server, err := web.New(cfg, owners, sessions, dendrophylax.New(cfg.DendrophylaxSocket), log)
	if err != nil {
		return err
	}
	httpServer := &http.Server{
		Addr:              cfg.Addr,
		Handler:           server.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Minute,
		WriteTimeout:      15 * time.Minute,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    1 << 20,
	}
	errs := make(chan error, 1)
	go func() {
		log.Info("cypress listening", "address", cfg.Addr, "version", version)
		errs <- httpServer.ListenAndServe()
	}()
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
	select {
	case <-signals:
	case err := <-errs:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return httpServer.Shutdown(ctx)
}
