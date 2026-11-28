// Command demo is a small HTTP service protected by the rate limiter. Run
// several copies behind a load balancer (deploy/docker-compose.yml) to see the
// memory backend over-admit and the Redis backend hold the limit.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/mahermubeen/redis-rate-limiter/limiter"
	"github.com/mahermubeen/redis-rate-limiter/limiter/breaker"
	"github.com/mahermubeen/redis-rate-limiter/limiter/memory"
	"github.com/mahermubeen/redis-rate-limiter/limiter/redislimiter"
	"github.com/mahermubeen/redis-rate-limiter/middleware"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("fatal", "err", err.Error())
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	log = log.With("instance", cfg.InstanceID)

	var rdb *redis.Client
	if cfg.Backend == "redis" {
		opts, err := redis.ParseURL(cfg.RedisURL)
		if err != nil {
			return fmt.Errorf("REDIS_URL: %w", err)
		}
		opts.DialTimeout, opts.ReadTimeout, opts.WriteTimeout = time.Second, 100*time.Millisecond, 100*time.Millisecond
		rdb = redis.NewClient(opts)
		defer func() { _ = rdb.Close() }()
	}

	handler, err := newServer(cfg, rdb, log)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", cfg.Addr, "backend", cfg.Backend, "algorithm", cfg.Algorithm,
			"limit", cfg.Rule.Limit, "window", cfg.Rule.Window.String(), "fail_open", cfg.FailOpen)
		errc <- srv.ListenAndServe()
	}()
	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		log.Info("shutting down")
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

// newServer wires routes. rdb is nil for the memory backend.
func newServer(cfg config, rdb redis.UniversalClient, log *slog.Logger) (http.Handler, error) {
	lim, err := newLimiter(cfg, rdb)
	if err != nil {
		return nil, err
	}
	brk := breaker.New(lim, 5, 5*time.Second)

	ips, err := middleware.NewIPResolver(cfg.TrustedProxies)
	if err != nil {
		return nil, err
	}
	metrics := middleware.NewMetrics()
	limit, err := middleware.New(middleware.Config{
		Name:     "api",
		Limiter:  brk,
		Key:      middleware.ByAPIKeyOrIP(cfg.APIKeyHeader, ips),
		FailOpen: cfg.FailOpen,
		Timeout:  cfg.Timeout,
		Logger:   log,
		Metrics:  metrics,
	})
	if err != nil {
		return nil, err
	}

	mux := http.NewServeMux()
	mux.Handle("GET /api/hello", limit(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"message": "hello", "instance": cfg.InstanceID})
	})))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if rdb != nil {
			ctx, cancel := context.WithTimeout(r.Context(), 200*time.Millisecond)
			defer cancel()
			if err := rdb.Ping(ctx).Err(); err != nil {
				// Still serving (fail-open/closed handles it), but tell the
				// orchestrator the dependency is down.
				http.Error(w, "redis unavailable", http.StatusServiceUnavailable)
				return
			}
		}
		w.WriteHeader(http.StatusOK)
	})
	mux.Handle("GET /metrics", metrics.Handler())
	return mux, nil
}

func newLimiter(cfg config, rdb redis.UniversalClient) (limiter.Limiter, error) {
	switch {
	case cfg.Backend == "memory":
		return memory.NewFixedWindow(cfg.Rule)
	case rdb == nil:
		return nil, errors.New("redis backend selected but no client")
	case cfg.Algorithm == "token":
		return redislimiter.NewTokenBucket(rdb, cfg.Rule, "")
	default:
		return redislimiter.NewSlidingWindow(rdb, cfg.Rule, "")
	}
}
