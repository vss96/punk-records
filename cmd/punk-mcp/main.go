package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/vss96/punk-records/internal/api"
	"github.com/vss96/punk-records/internal/config"
	"github.com/vss96/punk-records/internal/mcpserver"
)

func main() {
	// Stdio transport uses stdout strictly for JSON-RPC frames; log only to stderr.
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	cfg := config.LoadMCPClientConfig()

	client := api.NewClient(cfg.ServerURL, cfg.APIKey, nil)
	server := mcpserver.NewServer(client, cfg.DefaultContext)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := server.Run(ctx, &mcp.StdioTransport{}); err != nil {
		logger.Error("mcp stdio server stopped with error", "error", err)
		os.Exit(1)
	}
}
