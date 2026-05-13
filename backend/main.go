package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

var (
	version = "dev"
	commit  = "unknown"
)

func main() {
	healthcheck := flag.Bool("healthcheck", false, "perform an HTTP health check against $LISTEN_ADDR and exit")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Printf("download-speedup %s (%s)\n", version, commit)
		return
	}
	if *healthcheck {
		runHealthcheck()
		return
	}

	cfg, err := LoadConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, "config error:", err)
		os.Exit(2)
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))
	slog.SetDefault(logger)
	logger.Info("starting download-speedup",
		"version", version, "commit", commit,
		"listen", cfg.ListenAddr,
		"domain_mode", cfg.DomainMode,
		"allowed_domains_count", len(cfg.AllowedDomains),
		"max_file_size", cfg.MaxFileSize,
	)

	stats := NewStats()
	limiter := NewRateLimiter()
	proxy := NewProxy(cfg, stats, limiter, logger)
	router := &Router{cfg: cfg, proxy: proxy, stats: stats}

	handler := chain(
		router,
		recoveryMiddleware(logger),
		requestIDMiddleware,
		loggingMiddleware(logger, cfg.TrustProxy),
		securityHeadersMiddleware,
	)

	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           handler,
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
		// WriteTimeout / ReadTimeout are deliberately not set: downloads stream
		// for arbitrary durations bounded by Config.RequestTimeout (per-request ctx).
	}

	errCh := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	select {
	case sig := <-sigCh:
		logger.Info("shutdown signal received", "signal", sig.String())
	case err := <-errCh:
		logger.Error("server failed", "error", err)
		os.Exit(1)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		logger.Error("graceful shutdown failed", "error", err)
		os.Exit(1)
	}
	logger.Info("shutdown complete")
}

// runHealthcheck is invoked by `speedup -healthcheck` (used as the Docker
// healthcheck command). It probes /healthz on the configured listener.
func runHealthcheck() {
	addr := os.Getenv("LISTEN_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	if addr[0] == ':' {
		addr = "127.0.0.1" + addr
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/healthz", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		fmt.Fprintln(os.Stderr, "healthcheck failed:", err)
		os.Exit(1)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		fmt.Fprintln(os.Stderr, "healthcheck status:", resp.Status)
		os.Exit(1)
	}
}
