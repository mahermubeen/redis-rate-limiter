package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/mahermubeen/redis-rate-limiter/limiter"
)

// config is read from the environment and validated before the server starts;
// the process refuses to boot with a bad value.
type config struct {
	Addr           string
	Backend        string // "redis" or "memory"
	Algorithm      string // "sliding" or "token"
	RedisURL       string
	Rule           limiter.Rule
	FailOpen       bool
	Timeout        time.Duration
	TrustedProxies []string
	APIKeyHeader   string
	InstanceID     string
}

func loadConfig(getenv func(string) string) (config, error) {
	get := func(k, def string) string {
		if v := strings.TrimSpace(getenv(k)); v != "" {
			return v
		}
		return def
	}
	c := config{
		Addr:         get("ADDR", ":8080"),
		Backend:      get("LIMITER_BACKEND", "redis"),
		Algorithm:    get("ALGORITHM", "sliding"),
		RedisURL:     get("REDIS_URL", "redis://localhost:6379/0"),
		APIKeyHeader: get("API_KEY_HEADER", "X-API-Key"),
		InstanceID:   get("INSTANCE_ID", "local"),
	}
	var err error
	if c.Rule.Limit, err = strconv.ParseInt(get("LIMIT", "10"), 10, 64); err != nil {
		return c, fmt.Errorf("LIMIT: %w", err)
	}
	if c.Rule.Window, err = time.ParseDuration(get("WINDOW", "10s")); err != nil {
		return c, fmt.Errorf("WINDOW: %w", err)
	}
	if err := c.Rule.Validate(); err != nil {
		return c, err
	}
	if c.FailOpen, err = strconv.ParseBool(get("FAIL_OPEN", "true")); err != nil {
		return c, fmt.Errorf("FAIL_OPEN: %w", err)
	}
	if c.Timeout, err = time.ParseDuration(get("LIMITER_TIMEOUT", "50ms")); err != nil || c.Timeout <= 0 {
		return c, fmt.Errorf("LIMITER_TIMEOUT: must be a positive duration")
	}
	if p := get("TRUSTED_PROXIES", ""); p != "" {
		c.TrustedProxies = strings.Split(p, ",")
	}
	switch c.Backend {
	case "redis", "memory":
	default:
		return c, fmt.Errorf("LIMITER_BACKEND: want redis or memory, got %q", c.Backend)
	}
	switch c.Algorithm {
	case "sliding", "token":
	default:
		return c, fmt.Errorf("ALGORITHM: want sliding or token, got %q", c.Algorithm)
	}
	if c.Backend == "memory" && c.Algorithm != "sliding" {
		return c, fmt.Errorf("ALGORITHM: the memory backend only implements a fixed window; use ALGORITHM=sliding")
	}
	return c, nil
}
