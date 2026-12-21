package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/vss96/punk-records/internal/api"
	"github.com/vss96/punk-records/internal/config"
	"github.com/vss96/punk-records/internal/mcpserver"
	"github.com/vss96/punk-records/internal/version"
)

func main() {
	showVersion := flag.Bool("version", false, "Print version information and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version.Format("punk-mcp"))
		return
	}

	// Stdio transport uses stdout strictly for JSON-RPC frames; log only to stderr.
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	cfg, err := config.LoadMCPClientConfig()
	if err != nil {
		logger.Error("invalid mcp client configuration", "error", err)
		os.Exit(1)
	}

	client := api.NewClient(cfg.ServerURL, cfg.APIKey, nil)
	server := mcpserver.NewServer(client, cfg.DefaultContext)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := server.Run(ctx, &mcp.StdioTransport{}); err != nil {
		logger.Error("mcp stdio server stopped with error", "error", err)
		os.Exit(1)
	}
}
