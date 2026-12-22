// Command api is the service entrypoint.
//
// It loads config, opens dependencies, starts the HTTP server, and drains
// cleanly on SIGTERM.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"
	redislog "github.com/redis/go-redis/v9/logging"

	"github.com/teo-garcia/gin-template-monolith/internal/config"
	"github.com/teo-garcia/gin-template-monolith/internal/server"
	"github.com/teo-garcia/gin-template-monolith/internal/shared/database"
	"github.com/teo-garcia/gin-template-monolith/internal/shared/logging"
	"github.com/teo-garcia/gin-template-monolith/internal/shared/metrics"
	"github.com/teo-garcia/gin-template-monolith/internal/shared/tracing"
)

func main() {
	if failure := run(); failure != "" {
		logging.Bootstrap().Error("app.error", "error_kind", failure)
		os.Exit(1)
	}
}

func run() string {
	cfg, err := config.Load()
	if err != nil {
		return "configuration"
	}

	logger := logging.New(cfg)
	slog.SetDefault(logger)

	// Signals cancel this context, which unwinds startup and serving alike.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	shutdownTracing, err := tracing.Setup(ctx, cfg)
	if err != nil {
		return "tracing"
	}

	db, err := database.Connect(ctx, cfg)
	if err != nil {
		return "database_connect"
	}
	defer func() {
		if err := database.Close(db); err != nil {
			logger.Warn("closing database failed")
		}
	}()

	// Driver retry diagnostics can include connection details. Report availability
	// via our startup and rate limiter events instead.
	redislog.Disable()
	rdb := redis.NewClient(&redis.Options{
		Addr:     cfg.Redis.Addr(),
		Password: cfg.Redis.Password,
		DB:       cfg.Redis.DB,
		// Short timeouts and one retry: with Redis down, requests must fail
		// open in about a second instead of queueing behind dial attempts.
		DialTimeout:  cfg.Redis.Timeout,
		ReadTimeout:  cfg.Redis.Timeout,
		WriteTimeout: cfg.Redis.Timeout,
		MaxRetries:   1,
	})
	defer func() {
		if err := rdb.Close(); err != nil {
			logger.Warn("closing redis client failed")
		}
	}()

	// Redis backs rate limiting and caching, not correctness. A cold start with
	// Redis down should degrade, not refuse to boot.
	pingCtx, cancelPing := context.WithTimeout(ctx, 3*time.Second)
	if err := rdb.Ping(pingCtx).Err(); err != nil {
		logger.Warn("redis unreachable at startup; rate limiting will fail open")
	}
	cancelPing()

	handler := server.New(cfg, server.Dependencies{
		Database: db,
		Redis:    rdb,
		Logger:   logger,
		Metrics:  metrics.New(),
	})

	httpServer := &http.Server{
		// 0.0.0.0 so the container is reachable from outside its namespace.
		Addr:    net.JoinHostPort("0.0.0.0", fmt.Sprint(cfg.App.Port)),
		Handler: handler,
		// Bound every phase of a connection so a slow client cannot pin a
		// goroutine and a file descriptor indefinitely.
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       cfg.App.RequestTimeout + 5*time.Second,
		WriteTimeout:      cfg.App.RequestTimeout + 10*time.Second,
		IdleTimeout:       120 * time.Second,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelError),
	}

	var lc net.ListenConfig
	listener, err := lc.Listen(ctx, "tcp", httpServer.Addr)
	if err != nil {
		return "listen"
	}
	serverErr := make(chan struct{}, 1)
	go func() {
		logger.Info("server listening",
			slog.String("addr", httpServer.Addr),
			slog.String("apiPrefix", cfg.App.APIPrefix),
			slog.Bool("docs", cfg.App.DocsEnabled))

		if err := httpServer.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- struct{}{}
		}
	}()

	select {
	case <-serverErr:
		return "serve"
	case <-ctx.Done():
		logger.Info("shutdown signal received, draining connections",
			slog.Duration("timeout", cfg.App.ShutdownTimeout))
	}

	// A fresh context: the signal context is already canceled, and draining
	// needs its own budget.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.App.ShutdownTimeout)
	defer cancel()

	var shutdownErr string
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		shutdownErr = "shutdown"
		logger.Error("graceful shutdown failed, closing forcibly")
		_ = httpServer.Close()
	}
	if err := shutdownTracing(shutdownCtx); err != nil {
		logger.Warn("flushing traces failed")
	}

	logger.Info("shutdown complete")
	return shutdownErr
}
