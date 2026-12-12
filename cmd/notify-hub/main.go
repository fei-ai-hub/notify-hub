package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"notify-hub/internal/channel"
	"notify-hub/internal/config"
	"notify-hub/internal/httpapi"
	"notify-hub/internal/service"
	"notify-hub/internal/store"
)

var version = "dev"

func main() {
	if err := run(); err != nil {
		slog.Error("notify-hub exited with error", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	logger := newLogger(cfg)
	slog.SetDefault(logger)

	if cfg.AdminAPIKey == "" {
		logger.Warn("NOTIFY_API_KEY/NOTIFY_ADMIN_API_KEY is not set; API authentication is disabled")
	}
	if cfg.SendAPIKey != "" {
		logger.Info("send-only API key is enabled")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer st.Close()

	registry, err := channel.NewRegistryWithPolicy(logger, cfg.WebhookAllowedHosts)
	if err != nil {
		return fmt.Errorf("configure channel registry: %w", err)
	}
	svc := service.New(st, registry, logger, cfg.DispatchTimeout, cfg.MaxConcurrentDeliveries)

	recovered, err := svc.RecoverInterrupted(ctx)
	if err != nil {
		return fmt.Errorf("recover interrupted notifications: %w", err)
	}
	if recovered > 0 {
		logger.Warn("reconciled notifications left unfinished or inconsistent by a previous process", "count", recovered)
	}

	if cfg.RetentionDays > 0 {
		retention := time.Duration(cfg.RetentionDays) * 24 * time.Hour
		purged, err := svc.PurgeExpired(ctx, retention)
		if err != nil {
			return fmt.Errorf("purge expired notifications: %w", err)
		}
		if purged > 0 {
			logger.Info("purged expired notifications", "count", purged, "retention_days", cfg.RetentionDays)
		}
		go purgeLoop(ctx, svc, logger, retention)
	}

	router := httpapi.NewRouter(cfg, svc, logger)

	server := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      cfg.DispatchTimeout + 30*time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}

	serverErr := make(chan error, 1)
	go func() {
		logger.Info("notify-hub started",
			"version", version,
			"http_addr", cfg.HTTPAddr,
			"db_path", cfg.DBPath,
			"auth_enabled", cfg.AdminAPIKey != "",
			"send_auth_enabled", cfg.SendAPIKey != "")
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
		}
	}()

	select {
	case err := <-serverErr:
		return fmt.Errorf("http server: %w", err)
	case <-ctx.Done():
		logger.Info("shutting down", "timeout", cfg.ShutdownTimeout)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown http server: %w", err)
	}
	return nil
}

func newLogger(cfg config.Config) *slog.Logger {
	options := &slog.HandlerOptions{Level: cfg.LogLevel}
	var handler slog.Handler
	if cfg.LogFormat == "json" {
		handler = slog.NewJSONHandler(os.Stdout, options)
	} else {
		handler = slog.NewTextHandler(os.Stdout, options)
	}
	return slog.New(handler)
}

// purgeLoop removes notifications older than retention once a day until the
// process shuts down.
func purgeLoop(ctx context.Context, svc *service.Service, logger *slog.Logger, retention time.Duration) {
	ticker := time.NewTicker(24 * time.Hour)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			purgeCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			removed, err := svc.PurgeExpired(purgeCtx, retention)
			cancel()
			if err != nil {
				logger.Error("purge expired notifications failed", "error", err)
				continue
			}
			if removed > 0 {
				logger.Info("purged expired notifications", "count", removed, "retention", retention.String())
			}
		}
	}
}
