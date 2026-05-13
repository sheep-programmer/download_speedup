package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

// Router holds dependencies for the HTTP handlers.
type Router struct {
	cfg   *Config
	proxy *Proxy
	stats *Stats
}

// ServeHTTP dispatches requests. We intentionally avoid http.ServeMux for the
// catch-all proxy route because ServeMux normalizes paths (collapsing "//" in
// "https://github.com/..."), which would mangle the embedded target URL.
// Instead we route manually and read r.RequestURI when we need the raw path.
func (h *Router) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path

	switch {
	case path == "/healthz" || path == "/health":
		h.handleHealth(w, r)
		return
	case path == "/api/stats":
		h.handleStats(w, r)
		return
	case path == "/api/config":
		h.handleConfig(w, r)
		return
	case path == "/api/generate":
		h.handleGenerate(w, r)
		return
	case path == "/api/proxy":
		h.handleProxyByQuery(w, r)
		return
	}

	// Catch-all: treat the rest of the request URI as the target URL.
	// Example: GET /https://github.com/user/repo/raw/main/file
	raw := r.RequestURI
	if i := strings.IndexByte(raw, '?'); i >= 0 {
		// Don't strip query — it's part of the upstream URL. We keep the full
		// request URI and only trim the leading slash.
	}
	target := strings.TrimPrefix(raw, "/")
	if target == "" || target == "favicon.ico" {
		writeErr(w, r, http.StatusNotFound, "not found")
		return
	}
	// If the raw path looks like an asset request (no scheme, no dot-host)
	// just 404 — these should be served by nginx, not the backend.
	if !looksLikeURL(target) {
		writeErr(w, r, http.StatusBadRequest,
			"path does not look like a URL — use https://<host>/<full-target-url> or /api/proxy?url=...")
		return
	}
	h.proxy.ServeProxy(w, r, target)
}

func looksLikeURL(s string) bool {
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
		return true
	}
	// Tolerate accidentally collapsed scheme.
	if strings.HasPrefix(s, "http:/") || strings.HasPrefix(s, "https:/") {
		return true
	}
	// Bare host form: <host>/<path>
	idx := strings.IndexByte(s, '/')
	host := s
	if idx > 0 {
		host = s[:idx]
	}
	return strings.Contains(host, ".") && !strings.ContainsAny(host, " \t\n")
}

func (h *Router) handleHealth(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = io.WriteString(w, `{"status":"ok"}`)
}

func (h *Router) handleStats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, r, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, h.stats.Snapshot())
}

func (h *Router) handleConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, r, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	domains := make([]string, 0, len(h.cfg.AllowedDomains))
	for d := range h.cfg.AllowedDomains {
		domains = append(domains, d)
	}
	sort.Strings(domains)
	writeJSON(w, http.StatusOK, map[string]any{
		"domain_mode":           h.cfg.DomainMode,
		"allowed_domains":       domains,
		"max_file_size":         h.cfg.MaxFileSize,
		"max_file_size_human":   humanBytes(h.cfg.MaxFileSize),
		"rate_limit_rps":        h.cfg.RateLimitRPS,
		"rate_limit_burst":      h.cfg.RateLimitBurst,
		"max_concurrent_per_ip": h.cfg.MaxConcurrentPerIP,
		"public_base_url":       h.cfg.PublicBaseURL,
	})
}

type generateReq struct {
	URL string `json:"url"`
}
type generateResp struct {
	OriginalURL    string `json:"original_url"`
	AcceleratedURL string `json:"accelerated_url"`
	Host           string `json:"host"`
	Allowed        bool   `json:"allowed"`
	Reason         string `json:"reason,omitempty"`
}

func (h *Router) handleGenerate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, r, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var body generateReq
	dec := json.NewDecoder(io.LimitReader(r.Body, 16*1024))
	if err := dec.Decode(&body); err != nil {
		writeErr(w, r, http.StatusBadRequest, "invalid JSON body")
		return
	}
	target, err := normalizeTargetURL(body.URL)
	if err != nil {
		writeJSON(w, http.StatusOK, generateResp{
			OriginalURL: body.URL, Allowed: false, Reason: err.Error(),
		})
		return
	}
	if !h.cfg.DomainAllowed(target.Host) {
		writeJSON(w, http.StatusOK, generateResp{
			OriginalURL: body.URL, Host: target.Host, Allowed: false,
			Reason: "host not in allowlist",
		})
		return
	}
	writeJSON(w, http.StatusOK, generateResp{
		OriginalURL:    body.URL,
		AcceleratedURL: buildAccelLink(r, h.cfg, target.String()),
		Host:           target.Host,
		Allowed:        true,
	})
}

func (h *Router) handleProxyByQuery(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("url")
	if q == "" {
		writeErr(w, r, http.StatusBadRequest, "missing ?url= parameter")
		return
	}
	// Browsers / curl may have double-encoded; tolerate one extra layer.
	if decoded, err := url.QueryUnescape(q); err == nil && strings.Contains(decoded, "://") {
		q = decoded
	}
	h.proxy.ServeProxy(w, r, q)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return jsonItoa(n) + " B"
	}
	div, exp := int64(unit), 0
	for k := n / unit; k >= unit; k /= unit {
		div *= unit
		exp++
	}
	val := float64(n) / float64(div)
	suffix := "KMGTPE"[exp : exp+1]
	return formatFloat(val) + " " + suffix + "iB"
}

func jsonItoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func formatFloat(f float64) string {
	b, _ := json.Marshal(f)
	s := string(b)
	if i := strings.Index(s, "."); i >= 0 && len(s)-i > 3 {
		s = s[:i+3]
	}
	return s
}
