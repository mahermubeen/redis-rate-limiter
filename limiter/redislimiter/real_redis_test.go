package redislimiter

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/mahermubeen/redis-rate-limiter/limiter"
)

// These run against a real Redis when REDIS_URL is set (CI service container,
// or `redis-server --port 6390` locally). Each test uses its own key prefix.
func realRedis(t *testing.T) *redis.Client {
	t.Helper()
	url := os.Getenv("REDIS_URL")
	if url == "" {
		t.Skip("REDIS_URL not set; skipping real-Redis tests")
	}
	opts, err := redis.ParseURL(url)
	if err != nil {
		t.Fatal(err)
	}
	c := redis.NewClient(opts)
	if err := c.Ping(context.Background()).Err(); err != nil {
		t.Fatalf("REDIS_URL set but Redis unreachable: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func uniquePrefix(t *testing.T) string {
	return fmt.Sprintf("rltest:%s:%d:", t.Name(), time.Now().UnixNano())
}

func TestRealRedisSlidingWindowConcurrentExact(t *testing.T) {
	c := realRedis(t)
	s, err := NewSlidingWindow(c, limiter.Rule{Limit: 50, Window: time.Hour}, uniquePrefix(t))
	if err != nil {
		t.Fatal(err)
	}
	assertExactUnderRace(t, s, "race", 50)
}

func TestRealRedisTokenBucketConcurrentExact(t *testing.T) {
	c := realRedis(t)
	tb, err := NewTokenBucket(c, limiter.Rule{Limit: 50, Window: time.Hour}, uniquePrefix(t))
	if err != nil {
		t.Fatal(err)
	}
	assertExactUnderRace(t, tb, "race", 50)
}

func TestRealRedisSlidingWindowRecovers(t *testing.T) {
	c := realRedis(t)
	s, _ := NewSlidingWindow(c, limiter.Rule{Limit: 2, Window: 200 * time.Millisecond}, uniquePrefix(t))
	ctx := context.Background()
	s.Allow(ctx, "k")
	s.Allow(ctx, "k")
	r, _ := s.Allow(ctx, "k")
	if r.Allowed {
		t.Fatal("3rd request allowed")
	}
	time.Sleep(r.RetryAfter + 450*time.Millisecond) // past both windows
	if r, err := s.Allow(ctx, "k"); err != nil || !r.Allowed {
		t.Fatalf("after waiting: %+v %v", r, err)
	}
}

func BenchmarkRealRedisSlidingWindow(b *testing.B) {
	url := os.Getenv("REDIS_URL")
	if url == "" {
		b.Skip("REDIS_URL not set")
	}
	opts, _ := redis.ParseURL(url)
	c := redis.NewClient(opts)
	defer c.Close()
	s, _ := NewSlidingWindow(c, limiter.Rule{Limit: 1 << 40, Window: time.Hour}, "rlbench:")
	ctx := context.Background()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := s.Allow(ctx, "bench"); err != nil {
				b.Fatal(err)
			}
		}
	})
}
