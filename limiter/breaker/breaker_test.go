package breaker

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mahermubeen/redis-rate-limiter/limiter"
)

type stub struct {
	err   error
	calls int
}

func (s *stub) Allow(context.Context, string) (limiter.Result, error) {
	s.calls++
	return limiter.Result{Allowed: s.err == nil}, s.err
}

func TestBreakerOpensAfterThresholdAndRecovers(t *testing.T) {
	now := time.Unix(0, 0)
	backend := &stub{err: errors.New("redis down")}
	b := New(backend, 3, 5*time.Second).WithClock(func() time.Time { return now })
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		if _, err := b.Allow(ctx, "k"); err == nil || errors.Is(err, ErrOpen) {
			t.Fatalf("call %d: want backend error, got %v", i, err)
		}
	}
	if !b.Open() {
		t.Fatal("breaker should be open after 3 failures")
	}
	if _, err := b.Allow(ctx, "k"); !errors.Is(err, ErrOpen) {
		t.Fatalf("open breaker: got %v", err)
	}
	if backend.calls != 3 {
		t.Fatalf("open breaker still called backend: %d calls", backend.calls)
	}

	// Half-open: one failure reopens immediately.
	now = now.Add(5 * time.Second)
	b.Allow(ctx, "k")
	if !b.Open() {
		t.Fatal("failure in half-open should reopen")
	}

	// Half-open success closes it.
	now = now.Add(5 * time.Second)
	backend.err = nil
	if r, err := b.Allow(ctx, "k"); err != nil || !r.Allowed {
		t.Fatalf("half-open success: %+v %v", r, err)
	}
	if b.Open() {
		t.Fatal("breaker should be closed after success")
	}
}

func TestBreakerIgnoresCallerErrors(t *testing.T) {
	backend := &stub{err: limiter.ErrInvalidKey}
	b := New(backend, 1, time.Minute)
	for i := 0; i < 5; i++ {
		b.Allow(context.Background(), "")
	}
	if b.Open() {
		t.Fatal("invalid-key errors must not open the breaker")
	}
}

func TestBreakerSuccessResetsFailureCount(t *testing.T) {
	backend := &stub{}
	b := New(backend, 2, time.Minute)
	ctx := context.Background()
	backend.err = errors.New("x")
	b.Allow(ctx, "k")
	backend.err = nil
	b.Allow(ctx, "k")
	backend.err = errors.New("x")
	b.Allow(ctx, "k")
	if b.Open() {
		t.Fatal("non-consecutive failures opened the breaker")
	}
}
