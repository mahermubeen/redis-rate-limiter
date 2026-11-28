package redislimiter

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/mahermubeen/redis-rate-limiter/limiter"
)

// windowStart is aligned to 10s and 1s windows.
var windowStart = time.Unix(1_700_000_000, 0).UTC()

func newMini(t *testing.T) (*redis.Client, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	mr.SetTime(windowStart)
	c := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = c.Close() })
	return c, mr
}

func mustSliding(t *testing.T, c redis.Scripter, limit int64, window time.Duration) *SlidingWindow {
	t.Helper()
	s, err := NewSlidingWindow(c, limiter.Rule{Limit: limit, Window: window}, "")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSlidingWindowAllowsLimitThenDenies(t *testing.T) {
	c, _ := newMini(t)
	s := mustSliding(t, c, 5, 10*time.Second)
	ctx := context.Background()
	for i := int64(0); i < 5; i++ {
		r, err := s.Allow(ctx, "user1")
		if err != nil || !r.Allowed || r.Remaining != 4-i {
			t.Fatalf("request %d: %+v %v", i, r, err)
		}
	}
	r, err := s.Allow(ctx, "user1")
	if err != nil || r.Allowed {
		t.Fatalf("6th request: %+v %v", r, err)
	}
	if r.RetryAfter != 10*time.Second || r.ResetAfter != 10*time.Second || r.Remaining != 0 {
		t.Fatalf("denied result: %+v", r)
	}
}

func TestSlidingWindowWeightsPreviousWindow(t *testing.T) {
	c, mr := newMini(t)
	s := mustSliding(t, c, 10, 10*time.Second)
	ctx := context.Background()
	for i := 0; i < 10; i++ {
		if r, _ := s.Allow(ctx, "k"); !r.Allowed {
			t.Fatalf("request %d denied", i)
		}
	}
	// Halfway into the next window, half of the previous 10 still count.
	mr.SetTime(windowStart.Add(15 * time.Second))
	for i := 0; i < 5; i++ {
		if r, _ := s.Allow(ctx, "k"); !r.Allowed {
			t.Fatalf("request %d in next window denied: %+v", i, r)
		}
	}
	r, _ := s.Allow(ctx, "k")
	if r.Allowed {
		t.Fatal("11th weighted request allowed")
	}
	// room = 10 - 5 - 1 = 4; need prev weight <= 0.4 → 6s into window → 1s from now.
	if r.RetryAfter != time.Second {
		t.Fatalf("RetryAfter = %s, want 1s", r.RetryAfter)
	}
	mr.SetTime(windowStart.Add(16 * time.Second))
	if r, _ := s.Allow(ctx, "k"); !r.Allowed {
		t.Fatalf("retry at RetryAfter should succeed: %+v", r)
	}
}

func TestSlidingWindowForgetsAfterTwoWindows(t *testing.T) {
	c, mr := newMini(t)
	s := mustSliding(t, c, 2, 10*time.Second)
	ctx := context.Background()
	s.Allow(ctx, "k")
	s.Allow(ctx, "k")
	mr.SetTime(windowStart.Add(25 * time.Second))
	r, _ := s.Allow(ctx, "k")
	if !r.Allowed || r.Remaining != 1 {
		t.Fatalf("after a gap the previous window must not count: %+v", r)
	}
}

func TestSlidingWindowSetsTTL(t *testing.T) {
	c, mr := newMini(t)
	s := mustSliding(t, c, 2, 10*time.Second)
	s.Allow(context.Background(), "k")
	if ttl := mr.TTL("rl:sw:{k}"); ttl != 20*time.Second {
		t.Fatalf("TTL = %s, want 20s", ttl)
	}
}

func TestSlidingWindowKeysAreIndependent(t *testing.T) {
	c, _ := newMini(t)
	s := mustSliding(t, c, 1, time.Minute)
	ctx := context.Background()
	if r, _ := s.Allow(ctx, "a"); !r.Allowed {
		t.Fatal("a denied")
	}
	if r, _ := s.Allow(ctx, "b"); !r.Allowed {
		t.Fatal("b denied by a's usage")
	}
}

func TestTokenBucketBurstThenRefill(t *testing.T) {
	c, mr := newMini(t)
	tb, err := NewTokenBucket(c, limiter.Rule{Limit: 5, Window: 5 * time.Second}, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		if r, _ := tb.Allow(ctx, "k"); !r.Allowed {
			t.Fatalf("burst request %d denied", i)
		}
	}
	r, _ := tb.Allow(ctx, "k")
	if r.Allowed || r.RetryAfter != time.Second {
		t.Fatalf("empty bucket: %+v", r)
	}
	mr.SetTime(windowStart.Add(time.Second))
	if r, _ := tb.Allow(ctx, "k"); !r.Allowed {
		t.Fatalf("one token should have refilled: %+v", r)
	}
	if r, _ := tb.Allow(ctx, "k"); r.Allowed {
		t.Fatal("only one token should have refilled")
	}
}

func TestTokenBucketClockGoingBackwardsDoesNotRefill(t *testing.T) {
	c, mr := newMini(t)
	tb, _ := NewTokenBucket(c, limiter.Rule{Limit: 1, Window: time.Second}, "")
	ctx := context.Background()
	tb.Allow(ctx, "k")
	mr.SetTime(windowStart.Add(-time.Hour))
	if r, _ := tb.Allow(ctx, "k"); r.Allowed {
		t.Fatal("clock moving backwards refilled the bucket")
	}
}

func TestAllowNRejectsBadCost(t *testing.T) {
	c, _ := newMini(t)
	s := mustSliding(t, c, 5, time.Second)
	for _, n := range []int64{0, -1, 6} {
		if _, err := s.AllowN(context.Background(), "k", n); !errors.Is(err, limiter.ErrInvalidRule) {
			t.Fatalf("AllowN(%d) err = %v", n, err)
		}
	}
}

func TestAllowNChargesCost(t *testing.T) {
	c, _ := newMini(t)
	s := mustSliding(t, c, 10, time.Minute)
	r, _ := s.AllowN(context.Background(), "k", 7)
	if !r.Allowed || r.Remaining != 3 {
		t.Fatalf("AllowN(7): %+v", r)
	}
	if r, _ := s.AllowN(context.Background(), "k", 4); r.Allowed {
		t.Fatal("cost 4 with 3 remaining was allowed")
	}
}

func TestRejectsBadKeyAndRule(t *testing.T) {
	c, _ := newMini(t)
	if _, err := NewSlidingWindow(c, limiter.Rule{Limit: 0, Window: time.Second}, ""); err == nil {
		t.Fatal("invalid rule accepted")
	}
	if _, err := NewSlidingWindow(nil, limiter.Rule{Limit: 1, Window: time.Second}, ""); err == nil {
		t.Fatal("nil client accepted")
	}
	s := mustSliding(t, c, 1, time.Second)
	if _, err := s.Allow(context.Background(), ""); !errors.Is(err, limiter.ErrInvalidKey) {
		t.Fatalf("empty key: %v", err)
	}
}

func TestScriptReloadedAfterFlush(t *testing.T) {
	c, _ := newMini(t)
	s := mustSliding(t, c, 5, time.Minute)
	ctx := context.Background()
	if _, err := s.Allow(ctx, "k"); err != nil {
		t.Fatal(err)
	}
	if err := c.ScriptFlush(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Allow(ctx, "k"); err != nil {
		t.Fatalf("after SCRIPT FLUSH: %v", err)
	}
}

func TestRedisDownReturnsError(t *testing.T) {
	c, mr := newMini(t)
	s := mustSliding(t, c, 5, time.Minute)
	mr.Close()
	if _, err := s.Allow(context.Background(), "k"); err == nil {
		t.Fatal("expected an error with Redis down")
	}
}

// The core property: many concurrent callers, exactly Limit allowed.
func assertExactUnderRace(t *testing.T, l limiter.Limiter, key string, limit int64) {
	t.Helper()
	var allowed, errs atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := l.Allow(context.Background(), key)
			switch {
			case err != nil:
				errs.Add(1)
			case r.Allowed:
				allowed.Add(1)
			}
		}()
	}
	wg.Wait()
	if errs.Load() != 0 || allowed.Load() != limit {
		t.Fatalf("allowed %d (errors %d), want exactly %d", allowed.Load(), errs.Load(), limit)
	}
}

func TestSlidingWindowConcurrentExact(t *testing.T) {
	c, _ := newMini(t)
	assertExactUnderRace(t, mustSliding(t, c, 50, time.Hour), "race", 50)
}

func TestTokenBucketConcurrentExact(t *testing.T) {
	c, _ := newMini(t)
	tb, _ := NewTokenBucket(c, limiter.Rule{Limit: 50, Window: time.Hour}, "")
	assertExactUnderRace(t, tb, "race", 50)
}
