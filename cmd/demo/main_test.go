package main

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/mahermubeen/redis-rate-limiter/limiter"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestLoadConfigDefaults(t *testing.T) {
	c, err := loadConfig(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.Backend != "redis" || c.Rule.Limit != 10 || c.Rule.Window != 10*time.Second || !c.FailOpen {
		t.Fatalf("defaults: %+v", c)
	}
}

func TestLoadConfigRejectsBadValues(t *testing.T) {
	for name, e := range map[string]map[string]string{
		"limit not a number":   {"LIMIT": "ten"},
		"zero limit":           {"LIMIT": "0"},
		"bad window":           {"WINDOW": "soon"},
		"bad backend":          {"LIMITER_BACKEND": "postgres"},
		"bad algorithm":        {"ALGORITHM": "magic"},
		"memory + token":       {"LIMITER_BACKEND": "memory", "ALGORITHM": "token"},
		"bad fail open":        {"FAIL_OPEN": "maybe"},
		"zero limiter timeout": {"LIMITER_TIMEOUT": "0s"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadConfig(env(e)); err == nil {
				t.Fatalf("accepted %v", e)
			}
		})
	}
}

func TestBadTrustedProxyFailsStartup(t *testing.T) {
	cfg, _ := loadConfig(env(map[string]string{"LIMITER_BACKEND": "memory", "TRUSTED_PROXIES": "nope"}))
	if _, err := newServer(cfg, nil, quietLog()); err == nil {
		t.Fatal("bad TRUSTED_PROXIES accepted")
	}
}

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// countAllowed sends n requests for one API key, round-robin across the
// instances (what a load balancer does), and counts the 200s.
func countAllowed(t *testing.T, instances []http.Handler, n int) int {
	t.Helper()
	allowed := 0
	for i := 0; i < n; i++ {
		r := httptest.NewRequest("GET", "/api/hello", nil)
		r.Header.Set("X-API-Key", "demo-key")
		rec := httptest.NewRecorder()
		instances[i%len(instances)].ServeHTTP(rec, r)
		switch rec.Code {
		case http.StatusOK:
			allowed++
		case http.StatusTooManyRequests:
		default:
			t.Fatalf("unexpected status %d: %s", rec.Code, rec.Body)
		}
	}
	return allowed
}

func threeInstances(t *testing.T, backend string, rdb redis.UniversalClient) []http.Handler {
	t.Helper()
	var hs []http.Handler
	for i := 0; i < 3; i++ {
		cfg := config{Backend: backend, Algorithm: "sliding", Rule: limiter.Rule{Limit: 10, Window: time.Hour},
			FailOpen: true, Timeout: time.Second, APIKeyHeader: "X-API-Key"}
		h, err := newServer(cfg, rdb, quietLog())
		if err != nil {
			t.Fatal(err)
		}
		hs = append(hs, h)
	}
	return hs
}

// The point of the project, as a test: with three instances, per-instance
// memory counters let 3x the limit through; the shared Redis limiter holds it.
func TestThreeInstancesMemoryOverAdmitsRedisHolds(t *testing.T) {
	if got := countAllowed(t, threeInstances(t, "memory", nil), 60); got != 30 {
		t.Fatalf("memory backend allowed %d of 60, want 30 (3 instances x limit 10)", got)
	}

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	if got := countAllowed(t, threeInstances(t, "redis", rdb), 60); got != 10 {
		t.Fatalf("redis backend allowed %d of 60, want exactly 10", got)
	}
}

func TestRedisDownFailOpenAndReadiness(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr(), MaxRetries: -1})
	t.Cleanup(func() { _ = rdb.Close() })
	h := threeInstances(t, "redis", rdb)[0]
	mr.Close()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/hello", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("fail-open with Redis down: status %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("/readyz with Redis down: status %d", rec.Code)
	}
}
