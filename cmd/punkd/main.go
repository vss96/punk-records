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
	cfg := config.LoadServerConfig()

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

	switch cfg.StorageBackend {
	case "postgres":
		if cfg.DatabaseURL == "" {
			logger.Error("DATABASE_URL is required when PUNK_STORAGE=postgres")
			os.Exit(1)
		}
		pgStore, err := postgres.New(ctx, cfg.DatabaseURL, emb.Dimensions())
		if err != nil {
			logger.Error("failed to initialize postgres store", "error", err)
			os.Exit(1)
		}
		st = pgStore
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

	httpSrv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           api.NewServer(svc, cfg.APIKey, mcpHandler).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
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
