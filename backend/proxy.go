package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Proxy implements the streaming HTTP proxy that fetches an upstream URL
// and pipes the response back to the caller with Range / resume support.
type Proxy struct {
	cfg     *Config
	client  *http.Client
	stats   *Stats
	limiter *RateLimiter
	log     *slog.Logger
}

func NewProxy(cfg *Config, stats *Stats, limiter *RateLimiter, log *slog.Logger) *Proxy {
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   cfg.UpstreamDialTimeout,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          200,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}
	return &Proxy{
		cfg: cfg,
		client: &http.Client{
			Transport: transport,
			// Follow redirects server-side so download clients that mishandle
			// nested URLs (e.g. IDM, 迅雷) see only the final 200 response.
			// Each hop is re-checked against the domain allowlist.
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 10 {
					return errors.New("stopped after 10 redirects")
				}
				if !cfg.DomainAllowed(req.URL.Host) {
					return fmt.Errorf("redirect target host %q not in allowlist", req.URL.Host)
				}
				return nil
			},
			Timeout: 0, // streams may run for hours; per-request ctx enforces RequestTimeout
		},
		stats:   stats,
		limiter: limiter,
		log:     log.With("component", "proxy"),
	}
}

// Headers we intentionally strip from the inbound request before forwarding.
var hopByHopRequest = map[string]struct{}{
	"connection":          {},
	"keep-alive":          {},
	"proxy-authenticate":  {},
	"proxy-authorization": {},
	"te":                  {},
	"trailer":             {},
	"transfer-encoding":   {},
	"upgrade":             {},
	"host":                {},
	"cookie":              {}, // do not forward client cookies upstream
	"x-forwarded-for":     {},
	"x-forwarded-host":    {},
	"x-forwarded-proto":   {},
	"x-real-ip":           {},
}

// Headers we strip from the upstream response before returning.
var hopByHopResponse = map[string]struct{}{
	"connection":         {},
	"keep-alive":         {},
	"proxy-authenticate": {},
	"trailer":            {},
	"transfer-encoding":  {},
	"upgrade":            {},
	"set-cookie":         {}, // never leak upstream cookies to clients
}

// ServeProxy is the main entry point. targetRaw is the URL the caller wants
// to download (already extracted from path or query string).
func (p *Proxy) ServeProxy(w http.ResponseWriter, r *http.Request, targetRaw string) {
	start := time.Now()
	clientIP := clientIP(r, p.cfg.TrustProxy)

	release, ok := p.limiter.Acquire(r.Context(), clientIP, p.cfg.MaxConcurrentPerIP, p.cfg.MaxConcurrentTotal)
	if !ok {
		// Client disconnected while queueing — nothing to send back.
		return
	}
	defer release()

	target, err := normalizeTargetURL(targetRaw)
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, "invalid target URL: "+err.Error())
		return
	}
	if !p.cfg.DomainAllowed(target.Host) {
		p.log.Warn("blocked upstream host", "host", target.Host, "ip", clientIP)
		writeErr(w, r, http.StatusForbidden,
			fmt.Sprintf("host %q is not in the allowlist; ask the administrator to enable it", target.Host))
		return
	}

	// Per-request lifetime guard.
	ctx, cancel := context.WithTimeout(r.Context(), p.cfg.RequestTimeout)
	defer cancel()

	upstreamReq, err := http.NewRequestWithContext(ctx, r.Method, target.String(), nil)
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, "failed to build upstream request")
		return
	}
	// Forward safe request headers (Range, If-None-Match, Accept, etc.).
	for k, vs := range r.Header {
		if _, drop := hopByHopRequest[strings.ToLower(k)]; drop {
			continue
		}
		for _, v := range vs {
			upstreamReq.Header.Add(k, v)
		}
	}
	// Identify ourselves but preserve the client's UA as a hint.
	if ua := r.Header.Get("User-Agent"); ua != "" {
		upstreamReq.Header.Set("User-Agent", ua)
	} else {
		upstreamReq.Header.Set("User-Agent", "download-speedup/1.0")
	}
	upstreamReq.Header.Set("X-Forwarded-By", "download-speedup")

	p.stats.StartRequest()
	statusForStats := 0
	var written int64
	defer func() {
		p.stats.EndRequest(statusForStats >= 200 && statusForStats < 400, written)
		p.stats.RecordRecent(RecentDownload{
			Timestamp: start.UTC(),
			URL:       target.String(),
			Host:      target.Host,
			Bytes:     written,
			Status:    statusForStats,
			DurationS: time.Since(start).Seconds(),
		})
	}()

	resp, err := p.client.Do(upstreamReq)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			statusForStats = 499
			return
		}
		p.log.Error("upstream request failed", "url", target.String(), "error", err)
		writeErr(w, r, http.StatusBadGateway, "upstream fetch failed: "+err.Error())
		statusForStats = http.StatusBadGateway
		return
	}
	defer resp.Body.Close()
	statusForStats = resp.StatusCode

	// Enforce max file size if we can determine it ahead of streaming.
	if resp.ContentLength > 0 && resp.ContentLength > p.cfg.MaxFileSize {
		writeErr(w, r, http.StatusRequestEntityTooLarge,
			fmt.Sprintf("file size %d exceeds limit %d", resp.ContentLength, p.cfg.MaxFileSize))
		statusForStats = http.StatusRequestEntityTooLarge
		return
	}

	// Copy upstream response headers (minus hop-by-hop + cookies).
	for k, vs := range resp.Header {
		if _, drop := hopByHopResponse[strings.ToLower(k)]; drop {
			continue
		}
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	// Encourage clients to save the file with a sensible name when upstream
	// did not provide a Content-Disposition.
	if w.Header().Get("Content-Disposition") == "" {
		if name := guessFilename(target); name != "" {
			w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
		}
	}
	w.Header().Set("X-Proxy-By", "download-speedup")
	w.WriteHeader(resp.StatusCode)

	// Stream the response. We cap by MaxFileSize so a streaming response with
	// an unknown Content-Length cannot exhaust disk/bandwidth.
	limited := &io.LimitedReader{R: resp.Body, N: p.cfg.MaxFileSize + 1}
	n, copyErr := io.Copy(w, limited)
	written = n
	if copyErr != nil && !errors.Is(copyErr, context.Canceled) {
		p.log.Warn("stream interrupted", "bytes", n, "error", copyErr)
	}
	if n > p.cfg.MaxFileSize {
		p.log.Warn("upstream exceeded max size cap, truncated", "limit", p.cfg.MaxFileSize)
	}
}

// normalizeTargetURL parses the raw user-supplied URL and applies a couple of
// safety rewrites (github.com/user/repo/blob/... -> raw.githubusercontent.com).
func normalizeTargetURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("empty URL")
	}
	// Tolerate URLs where the scheme separator was eaten by path cleaning,
	// e.g. "https:/github.com/..." or "https:github.com/...".
	if strings.HasPrefix(raw, "https:/") && !strings.HasPrefix(raw, "https://") {
		raw = "https://" + strings.TrimPrefix(raw, "https:/")
	}
	if strings.HasPrefix(raw, "http:/") && !strings.HasPrefix(raw, "http://") {
		raw = "http://" + strings.TrimPrefix(raw, "http:/")
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("unsupported scheme %q", u.Scheme)
	}
	if u.Host == "" {
		return nil, errors.New("missing host")
	}
	u.Host = strings.ToLower(u.Host)

	// Convenience: github.com/<user>/<repo>/blob/... has an HTML wrapper.
	// Rewrite to the raw content host so users can paste the page URL directly.
	if u.Host == "github.com" {
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) >= 5 && parts[2] == "blob" {
			u.Host = "raw.githubusercontent.com"
			u.Path = "/" + parts[0] + "/" + parts[1] + "/" + strings.Join(parts[3:], "/")
		}
	}
	return u, nil
}

// buildAccelLink converts an upstream URL into a URL pointing back at us.
func buildAccelLink(r *http.Request, cfg *Config, target string) string {
	base := cfg.PublicBaseURL
	if base == "" {
		scheme := "https"
		if r.TLS == nil && r.Header.Get("X-Forwarded-Proto") != "https" {
			scheme = "http"
		}
		host := r.Host
		if cfg.TrustProxy {
			if h := r.Header.Get("X-Forwarded-Host"); h != "" {
				host = h
			}
		}
		base = scheme + "://" + host
	}
	return base + "/" + target
}

func clientIP(r *http.Request, trustProxy bool) string {
	if trustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			if i := strings.Index(xff, ","); i > 0 {
				return strings.TrimSpace(xff[:i])
			}
			return strings.TrimSpace(xff)
		}
		if rip := r.Header.Get("X-Real-IP"); rip != "" {
			return strings.TrimSpace(rip)
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func guessFilename(u *url.URL) string {
	idx := strings.LastIndex(u.Path, "/")
	if idx < 0 || idx == len(u.Path)-1 {
		return ""
	}
	name := u.Path[idx+1:]
	// Strip control chars and quotes.
	name = strings.Map(func(r rune) rune {
		if r < 32 || r == '"' || r == '\\' {
			return -1
		}
		return r
	}, name)
	return name
}

func writeErr(w http.ResponseWriter, r *http.Request, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	body := `{"error":` + strconv.Quote(msg) + `,"status":` + strconv.Itoa(code) + `}`
	_, _ = io.WriteString(w, body)
}
