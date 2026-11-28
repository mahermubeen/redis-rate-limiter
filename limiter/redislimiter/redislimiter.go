// Package redislimiter implements distributed rate limiters whose state lives
// in Redis. Each decision is one Lua script, so "check the count and
// increment it" is atomic: two instances racing on the same key can't both
// take the last slot. Scripts are sent by SHA (EVALSHA) and reloaded
// automatically if Redis restarted and lost its script cache.
package redislimiter

import (
	"context"
	_ "embed"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/mahermubeen/redis-rate-limiter/limiter"
)

var (
	//go:embed sliding_window.lua
	slidingWindowSrc string
	//go:embed token_bucket.lua
	tokenBucketSrc string

	slidingWindowScript = redis.NewScript(slidingWindowSrc)
	tokenBucketScript   = redis.NewScript(tokenBucketSrc)
)

// DefaultPrefix namespaces limiter keys in Redis.
const DefaultPrefix = "rl:"

// scripted is the shared implementation: one script, one rule.
type scripted struct {
	client redis.Scripter
	script *redis.Script
	rule   limiter.Rule
	prefix string
}

func newScripted(client redis.Scripter, script *redis.Script, rule limiter.Rule, prefix string) (scripted, error) {
	if client == nil {
		return scripted{}, fmt.Errorf("redislimiter: nil client")
	}
	if err := rule.Validate(); err != nil {
		return scripted{}, err
	}
	if prefix == "" {
		prefix = DefaultPrefix
	}
	return scripted{client: client, script: script, rule: rule, prefix: prefix}, nil
}

// Allow implements limiter.Limiter with a cost of 1.
func (s scripted) Allow(ctx context.Context, key string) (limiter.Result, error) {
	return s.AllowN(ctx, key, 1)
}

// AllowN charges n units at once (e.g. LLM tokens instead of requests).
func (s scripted) AllowN(ctx context.Context, key string, n int64) (limiter.Result, error) {
	if err := limiter.CheckKey(key); err != nil {
		return limiter.Result{}, err
	}
	if n <= 0 || n > s.rule.Limit {
		return limiter.Result{}, fmt.Errorf("%w: cost must be in 1..%d, got %d", limiter.ErrInvalidRule, s.rule.Limit, n)
	}
	vals, err := s.script.Run(ctx, s.client,
		[]string{limiter.RedisKey(s.prefix, key)},
		s.rule.Limit, s.rule.Window.Milliseconds(), n,
	).Int64Slice()
	if err != nil {
		return limiter.Result{}, fmt.Errorf("redislimiter: %w", err)
	}
	if len(vals) != 4 {
		return limiter.Result{}, fmt.Errorf("redislimiter: script returned %d values, want 4", len(vals))
	}
	return limiter.Result{
		Allowed:    vals[0] == 1,
		Limit:      s.rule.Limit,
		Remaining:  vals[1],
		RetryAfter: time.Duration(vals[2]) * time.Millisecond,
		ResetAfter: time.Duration(vals[3]) * time.Millisecond,
	}, nil
}

// SlidingWindow allows Rule.Limit requests in any Rule.Window-long period
// (approximately: it weights the previous fixed window by its overlap).
type SlidingWindow struct{ scripted }

// NewSlidingWindow returns a sliding-window-counter limiter. client may be a
// *redis.Client, *redis.ClusterClient or *redis.Ring. An empty prefix means
// DefaultPrefix + "sw:".
func NewSlidingWindow(client redis.Scripter, rule limiter.Rule, prefix string) (*SlidingWindow, error) {
	if prefix == "" {
		prefix = DefaultPrefix + "sw:"
	}
	s, err := newScripted(client, slidingWindowScript, rule, prefix)
	if err != nil {
		return nil, err
	}
	return &SlidingWindow{s}, nil
}

// TokenBucket allows bursts of up to Rule.Limit and refills Rule.Limit tokens
// per Rule.Window.
type TokenBucket struct{ scripted }

// NewTokenBucket returns a token-bucket limiter. An empty prefix means
// DefaultPrefix + "tb:".
func NewTokenBucket(client redis.Scripter, rule limiter.Rule, prefix string) (*TokenBucket, error) {
	if prefix == "" {
		prefix = DefaultPrefix + "tb:"
	}
	s, err := newScripted(client, tokenBucketScript, rule, prefix)
	if err != nil {
		return nil, err
	}
	return &TokenBucket{s}, nil
}
