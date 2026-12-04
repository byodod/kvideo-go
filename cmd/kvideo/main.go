// Command kvideo is the Go rewrite of the KVideo aggregation platform.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"kvideo/internal/api"
	"kvideo/internal/auth"
	"kvideo/internal/config"
	"kvideo/internal/diagnostic"
	"kvideo/internal/health"
	"kvideo/internal/source"
	"kvideo/internal/stream"
	"kvideo/internal/web"
)

func main() {
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()

	cfg, err := config.Load()
	if err != nil {
		slog.Error("config load failed", "err", err)
		os.Exit(1)
	}
	if *showVersion {
		os.Stdout.WriteString(cfg.Version + "\n")
		return
	}

	level := slog.LevelInfo
	if cfg.Debug {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(log)

	store := source.NewStore(filepath.Join(cfg.DataDir, "sources.json"), cfg.Sources)
	for _, sub := range cfg.Subscriptions {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		raw, err := source.FetchSubscription(ctx, http.DefaultClient, sub)
		cancel()
		if err != nil {
			log.Warn("subscription fetch failed", "url", sub, "err", err)
			continue
		}
		list, perr := source.ParseSourcePayload(raw)
		if perr != nil {
			log.Warn("subscription parse failed", "url", sub, "err", perr)
			continue
		}
		res, ierr := source.Import(store, list)
		if ierr != nil {
			log.Warn("subscription import failed", "url", sub, "err", ierr)
			continue
		}
		log.Info("subscription merged", "url", sub, "imported", res.Imported, "updated", res.Updated, "total", res.Total)
	}
	client := source.NewClient()
	scorer := health.NewScorer()
	guard := stream.NewGuard(cfg.AllowPrivate, cfg.AllowHosts)
	proxy := stream.NewProxy(guard, scorer, int64(cfg.MediaCacheMB)<<20, cfg.Prefetch, cfg.SkipAds, log)
	streamProber := stream.NewProber(guard, cfg.Probe.Timeout, cfg.Probe.StreamTTL, log)
	am := auth.NewManager(cfg)

	renderer, err := web.New()
	if err != nil {
		log.Error("templates failed", "err", err)
		os.Exit(1)
	}

	errorLog, err := diagnostic.Open(filepath.Join(cfg.DataDir, "error-log.json"))
	if err != nil {
		log.Warn("error log unavailable", "err", err)
	} else {
		logCtx, stopLog := context.WithCancel(context.Background())
		logDone := make(chan struct{})
		go func() {
			defer close(logDone)
			errorLog.Run(logCtx, log)
		}()
		defer func() {
			stopLog()
			<-logDone
		}()
	}
	srv := api.New(cfg, store, client, scorer, am, proxy, streamProber, renderer, log, errorLog)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	httpSrv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	log.Info("kvideo-go starting",
		"addr", cfg.Addr,
		"sources", len(store.List()),
		"gate", am.HasAdminGate(),
		"premium_gate", am.HasPremiumGate(),
		"media_cache_mb", cfg.MediaCacheMB,
		"data_dir", cfg.DataDir,
		"version", cfg.Version,
	)

	errCh := make(chan error, 1)
	go func() {
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		log.Error("server error", "err", err)
		os.Exit(1)
	case <-ctx.Done():
		log.Info("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutdownCtx)
	}
}
