// Package limiter defines the rate-limiter contract shared by every backend.
//
// Backends:
//   - memory.FixedWindow: in-process, one counter per instance. Correct on a
//     single server, wrong as soon as you run several (each allows the limit).
//   - redislimiter.SlidingWindow and redislimiter.TokenBucket: state in Redis,
//     check-and-update done atomically in a Lua script, so the limit holds
//     across any number of instances.
package limiter

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Result is the outcome of one Allow call.
type Result struct {
	Allowed bool
	// Limit is the maximum number of requests per window (or bucket capacity).
	Limit int64
	// Remaining is how many more requests would be allowed right now.
	Remaining int64
	// ResetAfter is when the quota is next replenished (window end / bucket refill).
	ResetAfter time.Duration
	// RetryAfter is a hint for denied requests: the earliest time a retry may
	// succeed. Zero when Allowed.
	RetryAfter time.Duration
}

// Limiter decides whether one request for key may proceed.
type Limiter interface {
	Allow(ctx context.Context, key string) (Result, error)
}

// Rule is "Limit requests per Window".
type Rule struct {
	Limit  int64
	Window time.Duration
}

// MaxWindow bounds windows so millisecond arithmetic in scripts can't overflow
// and keys can't be kept for absurd periods.
const MaxWindow = 7 * 24 * time.Hour

// ErrInvalidRule is returned by Rule.Validate.
var ErrInvalidRule = errors.New("invalid rate limit rule")

// Validate reports whether the rule can be enforced.
func (r Rule) Validate() error {
	switch {
	case r.Limit <= 0:
		return fmt.Errorf("%w: limit must be > 0, got %d", ErrInvalidRule, r.Limit)
	case r.Window < time.Millisecond:
		return fmt.Errorf("%w: window must be >= 1ms, got %s", ErrInvalidRule, r.Window)
	case r.Window > MaxWindow:
		return fmt.Errorf("%w: window must be <= %s, got %s", ErrInvalidRule, MaxWindow, r.Window)
	}
	return nil
}

// MaxKeyLen bounds the caller-supplied part of a key.
const MaxKeyLen = 200

// ErrInvalidKey is returned when a key is empty or too long.
var ErrInvalidKey = errors.New("invalid rate limit key")

// CheckKey validates a caller-supplied key.
func CheckKey(key string) error {
	if key == "" {
		return fmt.Errorf("%w: empty", ErrInvalidKey)
	}
	if len(key) > MaxKeyLen {
		return fmt.Errorf("%w: longer than %d bytes", ErrInvalidKey, MaxKeyLen)
	}
	return nil
}

// RedisKey builds the storage key "<prefix>{<key>}". The braces are a Redis
// Cluster hash tag, so everything for one caller lives in one slot. Braces in
// the caller's key are replaced so the caller can't move the hash tag.
func RedisKey(prefix, key string) string {
	safe := strings.NewReplacer("{", "(", "}", ")").Replace(key)
	return prefix + "{" + safe + "}"
}
