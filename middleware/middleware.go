// Package middleware enforces a limiter.Limiter on net/http handlers and
// writes standard rate-limit headers and RFC 9457 problem responses.
package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/mahermubeen/redis-rate-limiter/limiter"
)

// Config for New.
type Config struct {
	// Name labels metrics and logs, e.g. "api" or "login".
	Name    string
	Limiter limiter.Limiter
	Key     KeyFunc
	// FailOpen lets requests through when the limiter backend errors
	// (general traffic). false = fail closed with 503 (login, payments,
	// expensive AI calls).
	FailOpen bool
	// Timeout bounds the limiter call so a slow Redis can't stall requests.
	// Default 50ms.
	Timeout time.Duration
	Logger  *slog.Logger
	Metrics *Metrics
}

// New returns middleware enforcing cfg.
func New(cfg Config) (func(http.Handler) http.Handler, error) {
	if cfg.Limiter == nil || cfg.Key == nil {
		return nil, errors.New("middleware: Limiter and Key are required")
	}
	if cfg.Name == "" {
		cfg.Name = "default"
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 50 * time.Millisecond
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Metrics == nil {
		cfg.Metrics = NewMetrics()
	}
	rm := cfg.Metrics.route(cfg.Name)

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key, err := cfg.Key(r)
			if err != nil {
				writeProblem(w, r, http.StatusBadRequest, "Bad request", "could not identify the client")
				return
			}

			ctx, cancel := context.WithTimeout(r.Context(), cfg.Timeout)
			start := time.Now()
			res, err := cfg.Limiter.Allow(ctx, key)
			cancel()
			rm.observe(time.Since(start))

			if err != nil {
				rm.errors.Add(1)
				cfg.Logger.Warn("rate limiter unavailable",
					"route", cfg.Name, "fail_open", cfg.FailOpen, "err", err.Error())
				if cfg.FailOpen {
					rm.failOpen.Add(1)
					next.ServeHTTP(w, r)
					return
				}
				w.Header().Set("Retry-After", "1")
				writeProblem(w, r, http.StatusServiceUnavailable, "Service unavailable",
					"rate limiting is temporarily unavailable; try again shortly")
				return
			}

			setHeaders(w.Header(), res)
			if !res.Allowed {
				rm.denied.Add(1)
				w.Header().Set("Retry-After", strconv.FormatInt(ceilSeconds(res.RetryAfter), 10))
				writeProblem(w, r, http.StatusTooManyRequests, "Too many requests",
					"rate limit exceeded; retry after the time in the Retry-After header")
				return
			}
			rm.allowed.Add(1)
			next.ServeHTTP(w, r)
		})
	}, nil
}

// setHeaders writes the widely used RateLimit-Limit / -Remaining / -Reset
// fields (IETF httpapi-ratelimit-headers draft style). Reset is delta seconds.
func setHeaders(h http.Header, res limiter.Result) {
	h.Set("RateLimit-Limit", strconv.FormatInt(res.Limit, 10))
	h.Set("RateLimit-Remaining", strconv.FormatInt(max(res.Remaining, 0), 10))
	h.Set("RateLimit-Reset", strconv.FormatInt(ceilSeconds(res.ResetAfter), 10))
}

// ceilSeconds rounds up so clients never retry too early; minimum 1 for
// positive durations.
func ceilSeconds(d time.Duration) int64 {
	if d <= 0 {
		return 0
	}
	return int64(math.Ceil(d.Seconds()))
}

type problem struct {
	Type     string `json:"type"`
	Title    string `json:"title"`
	Status   int    `json:"status"`
	Detail   string `json:"detail"`
	Instance string `json:"instance"`
}

func writeProblem(w http.ResponseWriter, r *http.Request, status int, title, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(problem{
		Type: "about:blank", Title: title, Status: status, Detail: detail, Instance: r.URL.Path,
	})
}
