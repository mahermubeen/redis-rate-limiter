package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func req(remote string, xff ...string) *http.Request {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = remote
	for _, v := range xff {
		r.Header.Add("X-Forwarded-For", v)
	}
	return r
}

func TestClientIP(t *testing.T) {
	res, err := NewIPResolver([]string{"10.0.0.0/8", "192.168.1.5"})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name   string
		remote string
		xff    []string
		want   string
	}{
		{"direct client, no header", "203.0.113.7:5000", nil, "203.0.113.7"},
		{"untrusted peer cannot spoof", "203.0.113.7:5000", []string{"1.2.3.4"}, "203.0.113.7"},
		{"trusted proxy", "10.0.0.2:80", []string{"198.51.100.9"}, "198.51.100.9"},
		{"spoofed left entry ignored", "10.0.0.2:80", []string{"1.2.3.4, 198.51.100.9"}, "198.51.100.9"},
		{"two trusted hops", "10.0.0.2:80", []string{"198.51.100.9, 192.168.1.5"}, "198.51.100.9"},
		{"multiple header lines", "10.0.0.2:80", []string{"1.2.3.4", "198.51.100.9"}, "198.51.100.9"},
		{"garbage stops the walk", "10.0.0.2:80", []string{"198.51.100.9, not-an-ip"}, "10.0.0.2"},
		{"all hops trusted", "10.0.0.2:80", []string{"10.1.1.1"}, "10.1.1.1"},
		{"ipv4-mapped ipv6 peer", "[::ffff:203.0.113.7]:1", nil, "203.0.113.7"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := res.ClientIP(req(tc.remote, tc.xff...))
			if err != nil || got.String() != tc.want {
				t.Fatalf("ClientIP = %v, %v; want %s", got, err, tc.want)
			}
		})
	}
}

func TestNewIPResolverRejectsGarbage(t *testing.T) {
	if _, err := NewIPResolver([]string{"not-a-cidr"}); err == nil {
		t.Fatal("garbage CIDR accepted")
	}
}

func TestByIPGroupsIPv6By64(t *testing.T) {
	res, _ := NewIPResolver(nil)
	k1, _ := ByIP(res)(req("[2001:db8:1:2::1]:1"))
	k2, _ := ByIP(res)(req("[2001:db8:1:2:ffff::9]:1"))
	k3, _ := ByIP(res)(req("[2001:db8:1:3::1]:1"))
	if k1 != k2 || k1 == k3 || k1 != "ip6:2001:db8:1:2::/64" {
		t.Fatalf("keys: %q %q %q", k1, k2, k3)
	}
}

func TestByAPIKeyHashesKey(t *testing.T) {
	res, _ := NewIPResolver(nil)
	r := req("203.0.113.7:1")
	r.Header.Set("X-API-Key", "sk_test_secret")
	k, err := ByAPIKeyOrIP("X-API-Key", res)(r)
	if err != nil || !strings.HasPrefix(k, "key:") || strings.Contains(k, "secret") {
		t.Fatalf("key = %q, %v", k, err)
	}
	r.Header.Del("X-API-Key")
	if k, _ := ByAPIKeyOrIP("X-API-Key", res)(r); k != "ip:203.0.113.7" {
		t.Fatalf("fallback key = %q", k)
	}
}

func TestBadRemoteAddr(t *testing.T) {
	res, _ := NewIPResolver(nil)
	if _, err := ByIP(res)(req("garbage")); err == nil {
		t.Fatal("expected error")
	}
}

func FuzzClientIP(f *testing.F) {
	f.Add("10.0.0.2:80", "1.2.3.4, 5.6.7.8")
	f.Add("[::1]:1", ",,, ,")
	res, _ := NewIPResolver([]string{"10.0.0.0/8", "::1"})
	f.Fuzz(func(t *testing.T, remote, xff string) {
		r := req(remote, xff)
		a, err := res.ClientIP(r)
		if err == nil && !a.IsValid() {
			t.Fatalf("invalid addr without error for %q %q", remote, xff)
		}
	})
}
