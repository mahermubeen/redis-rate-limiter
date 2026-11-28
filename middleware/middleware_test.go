package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mahermubeen/redis-rate-limiter/limiter"
)

type fakeLimiter struct {
	res   limiter.Result
	err   error
	block bool
}

func (f fakeLimiter) Allow(ctx context.Context, _ string) (limiter.Result, error) {
	if f.block {
		<-ctx.Done()
		return limiter.Result{}, ctx.Err()
	}
	return f.res, f.err
}

var okHandler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") })

func serve(t *testing.T, cfg Config) *httptest.ResponseRecorder {
	t.Helper()
	if cfg.Key == nil {
		cfg.Key = func(*http.Request) (string, error) { return "k", nil }
	}
	cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	mw, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	mw(okHandler).ServeHTTP(rec, httptest.NewRequest("GET", "/api/x", nil))
	return rec
}

func TestAllowedSetsHeaders(t *testing.T) {
	rec := serve(t, Config{Limiter: fakeLimiter{res: limiter.Result{
		Allowed: true, Limit: 10, Remaining: 7, ResetAfter: 2500 * time.Millisecond,
	}}})
	if rec.Code != 200 || rec.Body.String() != "ok" {
		t.Fatalf("status %d body %q", rec.Code, rec.Body)
	}
	h := rec.Header()
	if h.Get("RateLimit-Limit") != "10" || h.Get("RateLimit-Remaining") != "7" || h.Get("RateLimit-Reset") != "3" {
		t.Fatalf("headers: %v", h)
	}
	if h.Get("Retry-After") != "" {
		t.Fatal("Retry-After on an allowed request")
	}
}

func TestDeniedReturns429Problem(t *testing.T) {
	rec := serve(t, Config{Limiter: fakeLimiter{res: limiter.Result{
		Allowed: false, Limit: 10, RetryAfter: 1200 * time.Millisecond, ResetAfter: 5 * time.Second,
	}}})
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status %d", rec.Code)
	}
	if rec.Header().Get("Retry-After") != "2" {
		t.Fatalf("Retry-After = %q, want 2 (rounded up)", rec.Header().Get("Retry-After"))
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("Content-Type %q", ct)
	}
	var p problem
	if err := json.NewDecoder(rec.Body).Decode(&p); err != nil || p.Status != 429 || p.Instance != "/api/x" {
		t.Fatalf("problem %+v %v", p, err)
	}
}

func TestBackendErrorFailOpen(t *testing.T) {
	rec := serve(t, Config{Limiter: fakeLimiter{err: errors.New("redis down")}, FailOpen: true})
	if rec.Code != 200 {
		t.Fatalf("fail-open status %d", rec.Code)
	}
}

func TestBackendErrorFailClosed(t *testing.T) {
	rec := serve(t, Config{Limiter: fakeLimiter{err: errors.New("redis down")}, FailOpen: false})
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("fail-closed status %d headers %v", rec.Code, rec.Header())
	}
	if strings.Contains(rec.Body.String(), "redis down") {
		t.Fatal("internal error leaked to client")
	}
}

func TestSlowBackendHitsTimeout(t *testing.T) {
	start := time.Now()
	rec := serve(t, Config{Limiter: fakeLimiter{block: true}, Timeout: 20 * time.Millisecond, FailOpen: true})
	if rec.Code != 200 {
		t.Fatalf("status %d", rec.Code)
	}
	if time.Since(start) > time.Second {
		t.Fatal("timeout did not bound the limiter call")
	}
}

func TestKeyErrorIs400(t *testing.T) {
	rec := serve(t, Config{
		Limiter: fakeLimiter{res: limiter.Result{Allowed: true}},
		Key:     func(*http.Request) (string, error) { return "", ErrNoClientIP },
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d", rec.Code)
	}
}

func TestNewRequiresLimiterAndKey(t *testing.T) {
	if _, err := New(Config{}); err == nil {
		t.Fatal("empty config accepted")
	}
}

func TestMetricsCountDecisions(t *testing.T) {
	m := NewMetrics()
	serve(t, Config{Name: "api", Metrics: m, Limiter: fakeLimiter{res: limiter.Result{Allowed: true}}})
	serve(t, Config{Name: "api", Metrics: m, Limiter: fakeLimiter{res: limiter.Result{Allowed: false}}})
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	body := rec.Body.String()
	for _, want := range []string{
		`ratelimit_decisions_total{route="api",decision="allowed"} 1`,
		`ratelimit_decisions_total{route="api",decision="denied"} 1`,
		`ratelimit_check_seconds_count{route="api"} 2`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("metrics missing %q:\n%s", want, body)
		}
	}
}
