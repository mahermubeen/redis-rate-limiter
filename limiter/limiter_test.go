package limiter

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestRuleValidate(t *testing.T) {
	cases := []struct {
		name string
		rule Rule
		ok   bool
	}{
		{"valid", Rule{Limit: 10, Window: time.Second}, true},
		{"zero limit", Rule{Limit: 0, Window: time.Second}, false},
		{"negative limit", Rule{Limit: -1, Window: time.Second}, false},
		{"sub-millisecond window", Rule{Limit: 1, Window: time.Microsecond}, false},
		{"window too long", Rule{Limit: 1, Window: MaxWindow + time.Second}, false},
		{"max window", Rule{Limit: 1, Window: MaxWindow}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.rule.Validate()
			if (err == nil) != tc.ok {
				t.Fatalf("Validate() = %v, want ok=%v", err, tc.ok)
			}
			if err != nil && !errors.Is(err, ErrInvalidRule) {
				t.Fatalf("error %v is not ErrInvalidRule", err)
			}
		})
	}
}

func TestCheckKey(t *testing.T) {
	if err := CheckKey(""); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("empty key: got %v", err)
	}
	if err := CheckKey(strings.Repeat("a", MaxKeyLen+1)); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("long key: got %v", err)
	}
	if err := CheckKey(strings.Repeat("a", MaxKeyLen)); err != nil {
		t.Fatalf("max-length key: got %v", err)
	}
}

func TestRedisKeyEscapesHashTag(t *testing.T) {
	got := RedisKey("rl:", "user}{evil")
	if got != "rl:{user)(evil}" {
		t.Fatalf("RedisKey = %q", got)
	}
}

// The caller's key must never be able to change which Redis Cluster slot is
// used: the stored key always has exactly one {...} holding the whole key.
func FuzzRedisKey(f *testing.F) {
	for _, s := range []string{"user42", "{x}", "}{", "ip:10.0.0.1", "a{b}c{d}"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, key string) {
		k := RedisKey("p:", key)
		if strings.Count(k, "{") != 1 || strings.Count(k, "}") != 1 {
			t.Fatalf("RedisKey(%q) = %q: want exactly one hash tag", key, k)
		}
		if !strings.HasPrefix(k, "p:{") || !strings.HasSuffix(k, "}") {
			t.Fatalf("RedisKey(%q) = %q: hash tag must wrap the whole key", key, k)
		}
	})
}
