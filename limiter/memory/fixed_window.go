// Package memory is an in-process fixed-window limiter.
//
// It exists as the baseline: correct on one instance, but every instance keeps
// its own counters, so N instances behind a load balancer allow N times the
// limit. See the distributed test in package demo and docs/decisions.
package memory

import (
	"context"
	"sync"
	"time"

	"github.com/mahermubeen/redis-rate-limiter/limiter"
)

type window struct {
	start time.Time
	count int64
}

// FixedWindow counts requests per key in fixed windows aligned to the epoch.
type FixedWindow struct {
	rule     limiter.Rule
	now      func() time.Time
	mu       sync.Mutex
	windows  map[string]*window
	maxKeys  int
	lastScan time.Time
}

// Option configures a FixedWindow.
type Option func(*FixedWindow)

// WithClock replaces time.Now, for tests.
func WithClock(now func() time.Time) Option { return func(f *FixedWindow) { f.now = now } }

// WithMaxKeys caps memory use; when full, expired windows are evicted and, if
// still full, new keys are denied rather than growing without bound.
func WithMaxKeys(n int) Option { return func(f *FixedWindow) { f.maxKeys = n } }

// NewFixedWindow returns a limiter for rule.
func NewFixedWindow(rule limiter.Rule, opts ...Option) (*FixedWindow, error) {
	if err := rule.Validate(); err != nil {
		return nil, err
	}
	f := &FixedWindow{rule: rule, now: time.Now, windows: map[string]*window{}, maxKeys: 100_000}
	for _, o := range opts {
		o(f)
	}
	return f, nil
}

// Allow implements limiter.Limiter.
func (f *FixedWindow) Allow(_ context.Context, key string) (limiter.Result, error) {
	if err := limiter.CheckKey(key); err != nil {
		return limiter.Result{}, err
	}
	now := f.now()
	start := now.Truncate(f.rule.Window)
	resetAfter := start.Add(f.rule.Window).Sub(now)

	f.mu.Lock()
	defer f.mu.Unlock()

	w, ok := f.windows[key]
	if !ok || !w.start.Equal(start) {
		if !ok && len(f.windows) >= f.maxKeys {
			f.evictExpired(start)
			if len(f.windows) >= f.maxKeys {
				return limiter.Result{Limit: f.rule.Limit, ResetAfter: resetAfter, RetryAfter: resetAfter}, nil
			}
		}
		w = &window{start: start}
		f.windows[key] = w
	}
	if now.Sub(f.lastScan) > f.rule.Window {
		f.evictExpired(start)
		f.lastScan = now
	}

	if w.count >= f.rule.Limit {
		return limiter.Result{Limit: f.rule.Limit, ResetAfter: resetAfter, RetryAfter: resetAfter}, nil
	}
	w.count++
	return limiter.Result{
		Allowed:    true,
		Limit:      f.rule.Limit,
		Remaining:  f.rule.Limit - w.count,
		ResetAfter: resetAfter,
	}, nil
}

// evictExpired drops windows older than the current one. O(keys); called at
// most once per window or when the map is full. Caller holds f.mu.
func (f *FixedWindow) evictExpired(current time.Time) {
	for k, w := range f.windows {
		if w.start.Before(current) {
			delete(f.windows, k)
		}
	}
}

// Len reports how many keys are tracked (for tests and metrics).
func (f *FixedWindow) Len() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.windows)
}
