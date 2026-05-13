package main

import (
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds runtime configuration loaded from environment variables.
// All knobs are validated at startup; misconfiguration fails fast.
type Config struct {
	ListenAddr           string
	MaxFileSize          int64
	RequestTimeout       time.Duration
	UpstreamDialTimeout  time.Duration
	RateLimitRPS         float64
	RateLimitBurst       int
	MaxConcurrentPerIP   int
	MaxConcurrentTotal   int
	AllowedDomains       map[string]struct{}
	DomainMode           string // "whitelist" or "open"
	LogLevel             slog.Level
	PublicBaseURL        string
	TrustProxy           bool
}

func LoadConfig() (*Config, error) {
	c := &Config{
		ListenAddr:          getEnv("LISTEN_ADDR", ":8080"),
		MaxFileSize:         getEnvInt64("MAX_FILE_SIZE", 10*1024*1024*1024),
		RequestTimeout:      time.Duration(getEnvInt64("REQUEST_TIMEOUT_SECONDS", 3600)) * time.Second,
		UpstreamDialTimeout: time.Duration(getEnvInt64("UPSTREAM_DIAL_TIMEOUT_SECONDS", 15)) * time.Second,
		RateLimitRPS:        getEnvFloat("RATE_LIMIT_RPS", 5),
		RateLimitBurst:      int(getEnvInt64("RATE_LIMIT_BURST", 20)),
		MaxConcurrentPerIP:  int(getEnvInt64("MAX_CONCURRENT_PER_IP", 4)),
		MaxConcurrentTotal:  int(getEnvInt64("MAX_CONCURRENT_TOTAL", 256)),
		DomainMode:          strings.ToLower(getEnv("DOMAIN_MODE", "whitelist")),
		PublicBaseURL:       strings.TrimRight(getEnv("PUBLIC_BASE_URL", ""), "/"),
		TrustProxy:          strings.EqualFold(getEnv("TRUST_PROXY", "true"), "true"),
	}

	raw := getEnv("ALLOWED_DOMAINS", "")
	c.AllowedDomains = make(map[string]struct{})
	for _, d := range strings.Split(raw, ",") {
		d = strings.TrimSpace(strings.ToLower(d))
		if d != "" {
			c.AllowedDomains[d] = struct{}{}
		}
	}

	switch strings.ToLower(getEnv("LOG_LEVEL", "info")) {
	case "debug":
		c.LogLevel = slog.LevelDebug
	case "warn", "warning":
		c.LogLevel = slog.LevelWarn
	case "error":
		c.LogLevel = slog.LevelError
	default:
		c.LogLevel = slog.LevelInfo
	}

	if c.DomainMode != "whitelist" && c.DomainMode != "open" {
		return nil, fmt.Errorf("invalid DOMAIN_MODE %q: must be 'whitelist' or 'open'", c.DomainMode)
	}
	if c.DomainMode == "whitelist" && len(c.AllowedDomains) == 0 {
		return nil, fmt.Errorf("DOMAIN_MODE=whitelist but ALLOWED_DOMAINS is empty — refusing to start in deny-all configuration")
	}
	if c.MaxFileSize <= 0 {
		return nil, fmt.Errorf("MAX_FILE_SIZE must be > 0")
	}
	if c.RateLimitBurst < 1 {
		c.RateLimitBurst = 1
	}
	return c, nil
}

func (c *Config) DomainAllowed(host string) bool {
	if c.DomainMode == "open" {
		return true
	}
	host = strings.ToLower(host)
	if _, ok := c.AllowedDomains[host]; ok {
		return true
	}
	// Allow subdomain matches: foo.bar.com matches when bar.com is whitelisted.
	for d := range c.AllowedDomains {
		if strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}

func getEnv(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

func getEnvInt64(key string, def int64) int64 {
	v := getEnv(key, "")
	if v == "" {
		return def
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return def
	}
	return n
}

func getEnvFloat(key string, def float64) float64 {
	v := getEnv(key, "")
	if v == "" {
		return def
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return def
	}
	return f
}
