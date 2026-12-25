package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/vss96/punk-records/internal/api"
	"github.com/vss96/punk-records/internal/config"
	"github.com/vss96/punk-records/internal/embedder"
	"github.com/vss96/punk-records/internal/mcpserver"
	"github.com/vss96/punk-records/internal/service"
	"github.com/vss96/punk-records/internal/store"
	"github.com/vss96/punk-records/internal/store/memory"
	"github.com/vss96/punk-records/internal/store/postgres"
	"github.com/vss96/punk-records/internal/version"
)

func main() {
	showVersion := flag.Bool("version", false, "Print version information and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version.Format("punkd"))
		return
	}

	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	slog.SetDefault(logger)
	if err := run(logger); err != nil {
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	cfg, err := config.LoadServerConfig()
	if err != nil {
		logger.Error("invalid server configuration", "error", err)
		return err
	}

	if cfg.OpenWithoutAuth() {
		logger.Warn("PUNK_API_KEY is not set and punkd is not limited to loopback; anyone who can reach this address can read and write every fact (set PUNK_API_KEY, or a loopback PUNK_ADDR)",
			"addr", cfg.ListenAddr)
	}

	emb, err := embedder.New(cfg.Embedder())
	if err != nil {
		logger.Error("failed to initialize embedding provider", "error", err)
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var st store.Store
	// readyCheck backs GET /readyz; nil (the memory store) means always ready.
	var readyCheck func(context.Context) error

	switch cfg.StorageBackend {
	case "postgres":
		if cfg.DatabaseURL == "" {
			err := errors.New("DATABASE_URL is required when PUNK_STORAGE=postgres")
			logger.Error(err.Error())
			return err
		}
		var pgOpts []postgres.Option
		if cfg.ExactSearchMaxFacts >= 0 {
			pgOpts = append(pgOpts, postgres.WithExactSearchMaxFacts(cfg.ExactSearchMaxFacts))
		}
		pgStore, err := postgres.New(ctx, cfg.DatabaseURL, emb.Dimensions(), pgOpts...)
		if err != nil {
			logger.Error("failed to initialize postgres store", "error", err)
			return err
		}
		st = pgStore
		readyCheck = pgStore.Ping
	case "memory":
		logger.Warn("running with in-memory store; facts will not persist across restarts (set DATABASE_URL for PostgreSQL)")
		st = memory.New()
	default:
		err := errors.New("unknown storage backend")
		logger.Error("unknown storage backend", "backend", cfg.StorageBackend)
		return err
	}
	defer func() { _ = st.Close() }()

	svc := service.New(st, emb)

	// Without PUNK_API_KEY punkd asks nobody for a key, so starting would
	// quietly open up a deployment that has them.
	if cfg.APIKey == "" {
		if err := refuseUnusedKeys(ctx, svc); err != nil {
			logger.Error("refusing to start without authentication", "error", err)
			return err
		}
	}

	cancel()

	// WriteTimeout is intentionally omitted because /mcp serves long-lived Streamable HTTP SSE streams.
	httpSrv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           api.NewServer(svc, cfg.APIKey, mcpserver.NewHTTPHandler(svc, cfg.DefaultContext), api.WithLogger(logger), api.WithReadinessCheck(readyCheck)).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	serveErr := make(chan error, 1)
	go func() {
		logger.Info("starting punkd",
			"version", version.Short(),
			"addr", cfg.ListenAddr,
			"storage", cfg.StorageBackend,
			"embedder", emb.Name(),
			"model", emb.Model(),
			"dimensions", emb.Dimensions(),
		)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
		}
	}()

	select {
	case err := <-serveErr:
		logger.Error("http server error", "error", err)
		return err
	case <-sigCtx.Done():
	}

	logger.Info("shutting down punkd")
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful shutdown error", "error", err)
		return err
	}
	return nil
}

// refuseUnusedKeys returns an error if there are named API keys still in use.
func refuseUnusedKeys(ctx context.Context, svc *service.Service) error {
	keys, err := svc.ListKeys(ctx)
	if err != nil {
		return fmt.Errorf("list api keys: %w", err)
	}
	for _, k := range keys {
		if k.RevokedAt == nil {
			return errors.New("the database has API keys, but PUNK_API_KEY is not set, so punkd would let anyone in without one; set PUNK_API_KEY (to go back to running without authentication, revoke every key first)")
		}
	}
	return nil
}
