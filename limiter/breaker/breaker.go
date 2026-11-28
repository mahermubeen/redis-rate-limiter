// Package breaker wraps a Limiter with a circuit breaker, so that when Redis
// is down requests stop paying a timeout each and get an immediate error the
// middleware can turn into fail-open or fail-closed.
package breaker

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/mahermubeen/redis-rate-limiter/limiter"
)

// ErrOpen is returned while the circuit is open.
var ErrOpen = errors.New("rate limiter circuit open")

type state int

const (
	closed state = iota
	open
	halfOpen
)

// Breaker opens after Threshold consecutive backend errors, stays open for
// Cooldown, then lets calls through again (half-open); the first failure in
// half-open reopens it, the first success closes it.
type Breaker struct {
	next      limiter.Limiter
	threshold int
	cooldown  time.Duration
	now       func() time.Time

	mu        sync.Mutex
	state     state
	failures  int
	openUntil time.Time
}

// New wraps next. threshold >= 1, cooldown > 0.
func New(next limiter.Limiter, threshold int, cooldown time.Duration) *Breaker {
	if threshold < 1 {
		threshold = 1
	}
	return &Breaker{next: next, threshold: threshold, cooldown: cooldown, now: time.Now}
}

// WithClock replaces time.Now, for tests.
func (b *Breaker) WithClock(now func() time.Time) *Breaker { b.now = now; return b }

// Allow implements limiter.Limiter.
func (b *Breaker) Allow(ctx context.Context, key string) (limiter.Result, error) {
	b.mu.Lock()
	if b.state == open {
		if b.now().Before(b.openUntil) {
			b.mu.Unlock()
			return limiter.Result{}, ErrOpen
		}
		b.state = halfOpen
	}
	b.mu.Unlock()

	res, err := b.next.Allow(ctx, key)

	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case err == nil:
		b.state, b.failures = closed, 0
	case errors.Is(err, limiter.ErrInvalidKey), errors.Is(err, limiter.ErrInvalidRule):
		// caller mistakes say nothing about backend health
	default:
		b.failures++
		if b.state == halfOpen || b.failures >= b.threshold {
			b.state, b.failures = open, 0
			b.openUntil = b.now().Add(b.cooldown)
		}
	}
	return res, err
}

// Open reports whether the circuit is currently open (for readiness/metrics).
func (b *Breaker) Open() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.state == open && b.now().Before(b.openUntil)
}
