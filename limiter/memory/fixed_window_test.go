package memory

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mahermubeen/redis-rate-limiter/limiter"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) Add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func newClock() *fakeClock { return &fakeClock{t: time.Unix(1_700_000_000, 0)} } // aligned to 10s

func TestFixedWindowAllowsLimitThenDenies(t *testing.T) {
	clk := newClock()
	f, err := NewFixedWindow(limiter.Rule{Limit: 3, Window: 10 * time.Second}, WithClock(clk.Now))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for i := int64(0); i < 3; i++ {
		res, err := f.Allow(ctx, "k")
		if err != nil || !res.Allowed || res.Remaining != 2-i {
			t.Fatalf("request %d: %+v %v", i, res, err)
		}
	}
	res, _ := f.Allow(ctx, "k")
	if res.Allowed || res.RetryAfter != 10*time.Second {
		t.Fatalf("4th request: %+v", res)
	}
	clk.Add(10 * time.Second)
	if res, _ := f.Allow(ctx, "k"); !res.Allowed {
		t.Fatalf("next window should allow: %+v", res)
	}
}

func TestFixedWindowKeysAreIndependent(t *testing.T) {
	f, _ := NewFixedWindow(limiter.Rule{Limit: 1, Window: time.Minute})
	ctx := context.Background()
	if r, _ := f.Allow(ctx, "a"); !r.Allowed {
		t.Fatal("a denied")
	}
	if r, _ := f.Allow(ctx, "b"); !r.Allowed {
		t.Fatal("b denied by a's usage")
	}
}

func TestFixedWindowRejectsBadKey(t *testing.T) {
	f, _ := NewFixedWindow(limiter.Rule{Limit: 1, Window: time.Minute})
	if _, err := f.Allow(context.Background(), ""); err == nil {
		t.Fatal("empty key accepted")
	}
}

func TestFixedWindowConcurrentExact(t *testing.T) {
	f, _ := NewFixedWindow(limiter.Rule{Limit: 50, Window: time.Hour})
	var allowed atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if r, err := f.Allow(context.Background(), "k"); err == nil && r.Allowed {
				allowed.Add(1)
			}
		}()
	}
	wg.Wait()
	if allowed.Load() != 50 {
		t.Fatalf("allowed %d, want 50", allowed.Load())
	}
}

func TestFixedWindowMaxKeysEvictsThenDenies(t *testing.T) {
	clk := newClock()
	f, _ := NewFixedWindow(limiter.Rule{Limit: 5, Window: 10 * time.Second}, WithClock(clk.Now), WithMaxKeys(2))
	ctx := context.Background()
	f.Allow(ctx, "a")
	f.Allow(ctx, "b")
	if r, _ := f.Allow(ctx, "c"); r.Allowed {
		t.Fatal("third key admitted while table is full of live windows")
	}
	clk.Add(10 * time.Second)
	if r, _ := f.Allow(ctx, "c"); !r.Allowed {
		t.Fatal("expired windows should have been evicted")
	}
	if f.Len() > 2 {
		t.Fatalf("Len = %d, want <= 2", f.Len())
	}
}
