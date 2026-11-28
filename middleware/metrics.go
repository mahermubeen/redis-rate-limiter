package middleware

import (
	"fmt"
	"io"
	"net/http"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// Metrics counts limiter decisions and latency per route, and serves them in
// the Prometheus text format. Kept dependency-free on purpose.
type Metrics struct {
	mu     sync.Mutex
	routes map[string]*routeMetrics
}

type routeMetrics struct {
	allowed, denied, errors, failOpen atomic.Int64
	buckets                           [len(latencyBuckets)]atomic.Int64
	count                             atomic.Int64
	sumMicros                         atomic.Int64
}

var latencyBuckets = [...]time.Duration{
	500 * time.Microsecond, time.Millisecond, 2 * time.Millisecond, 5 * time.Millisecond,
	10 * time.Millisecond, 25 * time.Millisecond, 50 * time.Millisecond, 100 * time.Millisecond,
}

// NewMetrics returns an empty registry.
func NewMetrics() *Metrics { return &Metrics{routes: map[string]*routeMetrics{}} }

func (m *Metrics) route(name string) *routeMetrics {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.routes[name]
	if !ok {
		r = &routeMetrics{}
		m.routes[name] = r
	}
	return r
}

func (r *routeMetrics) observe(d time.Duration) {
	r.count.Add(1)
	r.sumMicros.Add(d.Microseconds())
	for i, b := range latencyBuckets {
		if d <= b {
			r.buckets[i].Add(1)
		}
	}
}

// Handler serves /metrics.
func (m *Metrics) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		m.write(w)
	})
}

func (m *Metrics) write(w io.Writer) {
	m.mu.Lock()
	names := make([]string, 0, len(m.routes))
	for n := range m.routes {
		names = append(names, n)
	}
	m.mu.Unlock()
	sort.Strings(names)

	fmt.Fprintln(w, "# TYPE ratelimit_decisions_total counter")
	for _, n := range names {
		r := m.route(n)
		fmt.Fprintf(w, "ratelimit_decisions_total{route=%q,decision=\"allowed\"} %d\n", n, r.allowed.Load())
		fmt.Fprintf(w, "ratelimit_decisions_total{route=%q,decision=\"denied\"} %d\n", n, r.denied.Load())
		fmt.Fprintf(w, "ratelimit_decisions_total{route=%q,decision=\"fail_open\"} %d\n", n, r.failOpen.Load())
	}
	fmt.Fprintln(w, "# TYPE ratelimit_backend_errors_total counter")
	for _, n := range names {
		fmt.Fprintf(w, "ratelimit_backend_errors_total{route=%q} %d\n", n, m.route(n).errors.Load())
	}
	fmt.Fprintln(w, "# TYPE ratelimit_check_seconds histogram")
	for _, n := range names {
		r := m.route(n)
		for i, b := range latencyBuckets {
			fmt.Fprintf(w, "ratelimit_check_seconds_bucket{route=%q,le=\"%g\"} %d\n", n, b.Seconds(), r.buckets[i].Load())
		}
		fmt.Fprintf(w, "ratelimit_check_seconds_bucket{route=%q,le=\"+Inf\"} %d\n", n, r.count.Load())
		fmt.Fprintf(w, "ratelimit_check_seconds_sum{route=%q} %g\n", n, float64(r.sumMicros.Load())/1e6)
		fmt.Fprintf(w, "ratelimit_check_seconds_count{route=%q} %d\n", n, r.count.Load())
	}
}
