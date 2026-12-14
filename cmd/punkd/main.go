package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/vss96/punk-records/internal/api"
	"github.com/vss96/punk-records/internal/config"
	"github.com/vss96/punk-records/internal/embedder"
	"github.com/vss96/punk-records/internal/mcpserver"
	"github.com/vss96/punk-records/internal/service"
	"github.com/vss96/punk-records/internal/store"
	"github.com/vss96/punk-records/internal/store/memory"
	"github.com/vss96/punk-records/internal/store/postgres"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	slog.SetDefault(logger)
	cfg, err := config.LoadServerConfig()
	if err != nil {
		logger.Error("invalid server configuration", "error", err)
		os.Exit(1)
	}

	emb, err := embedder.New(embedder.Config{
		Provider:      cfg.EmbeddingProvider,
		Model:         cfg.EmbeddingModel,
		Dimensions:    cfg.EmbeddingDimensions,
		OpenAIAPIKey:  cfg.OpenAIAPIKey,
		OpenAIBaseURL: cfg.OpenAIBaseURL,
		GeminiAPIKey:  cfg.GeminiAPIKey,
		GeminiBaseURL: cfg.GeminiBaseURL,
		OllamaURL:     cfg.OllamaURL,
	})
	if err != nil {
		logger.Error("failed to initialize embedding provider", "error", err)
		os.Exit(1)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	var st store.Store
	// readyCheck backs GET /readyz; nil (the memory store) means always ready.
	var readyCheck func(context.Context) error

	switch cfg.StorageBackend {
	case "postgres":
		if cfg.DatabaseURL == "" {
			logger.Error("DATABASE_URL is required when PUNK_STORAGE=postgres")
			os.Exit(1)
		}
		var pgOpts []postgres.Option
		if cfg.ExactSearchMaxFacts >= 0 {
			pgOpts = append(pgOpts, postgres.WithExactSearchMaxFacts(cfg.ExactSearchMaxFacts))
		}
		pgStore, err := postgres.New(ctx, cfg.DatabaseURL, emb.Dimensions(), pgOpts...)
		if err != nil {
			logger.Error("failed to initialize postgres store", "error", err)
			os.Exit(1)
		}
		st = pgStore
		readyCheck = pgStore.Ping
	case "memory":
		logger.Warn("running with in-memory store; facts will not persist across restarts (set DATABASE_URL for PostgreSQL)")
		st = memory.New()
	default:
		logger.Error("unknown storage backend", "backend", cfg.StorageBackend)
		os.Exit(1)
	}
	cancel()
	defer func() { _ = st.Close() }()

	svc := service.New(st, emb)

	mcpHandler := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		ctxDefaults := cfg.DefaultContext.Merge(api.ContextFromHeaders(r))
		return mcpserver.NewServer(svc, ctxDefaults)
	}, nil)

	// WriteTimeout is intentionally omitted because /mcp serves long-lived Streamable HTTP SSE streams.
	httpSrv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           api.NewServer(svc, cfg.APIKey, mcpHandler, api.WithLogger(logger), api.WithReadinessCheck(readyCheck)).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		logger.Info("starting punkd",
			"addr", cfg.ListenAddr,
			"storage", cfg.StorageBackend,
			"embedder", emb.Name(),
			"model", emb.Model(),
			"dimensions", emb.Dimensions(),
		)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("http server error", "error", err)
			os.Exit(1)
		}
	}()

	<-sigCtx.Done()
	logger.Info("shutting down punkd")
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful shutdown error", "error", err)
	}
}
