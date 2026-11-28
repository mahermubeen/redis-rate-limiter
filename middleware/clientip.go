package middleware

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// IPResolver finds the real client IP. X-Forwarded-For is only believed when
// the direct peer is one of our own proxies; otherwise anyone could send
// "X-Forwarded-For: 1.2.3.4" and get a fresh rate limit on every request.
type IPResolver struct {
	trusted []netip.Prefix
}

// NewIPResolver parses CIDRs (or bare IPs) of proxies/load balancers we run.
func NewIPResolver(trustedCIDRs []string) (*IPResolver, error) {
	r := &IPResolver{}
	for _, c := range trustedCIDRs {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if !strings.Contains(c, "/") {
			a, err := netip.ParseAddr(c)
			if err != nil {
				return nil, fmt.Errorf("trusted proxy %q: %w", c, err)
			}
			c = netip.PrefixFrom(a, a.BitLen()).String()
		}
		p, err := netip.ParsePrefix(c)
		if err != nil {
			return nil, fmt.Errorf("trusted proxy %q: %w", c, err)
		}
		r.trusted = append(r.trusted, p.Masked())
	}
	return r, nil
}

func (r *IPResolver) isTrusted(a netip.Addr) bool {
	for _, p := range r.trusted {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// ErrNoClientIP means the peer address couldn't be parsed.
var ErrNoClientIP = errors.New("cannot determine client IP")

// ClientIP returns the client address. With a trusted peer it walks
// X-Forwarded-For from the right (the entries our proxies appended) and
// returns the first address that isn't one of our proxies.
func (r *IPResolver) ClientIP(req *http.Request) (netip.Addr, error) {
	peer, err := parseHostPort(req.RemoteAddr)
	if err != nil {
		return netip.Addr{}, ErrNoClientIP
	}
	if !r.isTrusted(peer) {
		return peer, nil
	}
	hops := forwardedHops(req.Header.Values("X-Forwarded-For"))
	for i := len(hops) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			// garbage in the chain: stop and use the last hop we could trust
			break
		}
		a = a.Unmap()
		if !r.isTrusted(a) {
			return a, nil
		}
		peer = a
	}
	return peer, nil
}

func forwardedHops(values []string) []string {
	var hops []string
	for _, v := range values {
		for _, h := range strings.Split(v, ",") {
			if h = strings.TrimSpace(h); h != "" {
				hops = append(hops, h)
			}
		}
	}
	return hops
}

func parseHostPort(s string) (netip.Addr, error) {
	host, _, err := net.SplitHostPort(s)
	if err != nil {
		host = s
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, err
	}
	return a.Unmap(), nil
}

// KeyFunc derives the rate-limit key for a request.
type KeyFunc func(*http.Request) (string, error)

// ByIP keys anonymous traffic by client IP. IPv6 clients are grouped by /64,
// because one user typically controls a whole /64 and could rotate addresses.
func ByIP(r *IPResolver) KeyFunc {
	return func(req *http.Request) (string, error) {
		a, err := r.ClientIP(req)
		if err != nil {
			return "", err
		}
		if a.Is6() {
			p, _ := a.Prefix(64)
			return "ip6:" + p.String(), nil
		}
		return "ip:" + a.String(), nil
	}
}

// ByAPIKeyOrIP keys by the API key in header when present, else by IP. The
// key is hashed so raw credentials never reach Redis or logs. The demo
// doesn't authenticate keys; a real service must verify the key first, or
// attackers mint unlimited fresh keys to dodge the limit.
func ByAPIKeyOrIP(header string, r *IPResolver) KeyFunc {
	byIP := ByIP(r)
	return func(req *http.Request) (string, error) {
		if k := req.Header.Get(header); k != "" {
			sum := sha256.Sum256([]byte(k))
			return "key:" + hex.EncodeToString(sum[:12]), nil
		}
		return byIP(req)
	}
}
