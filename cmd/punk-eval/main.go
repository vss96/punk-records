// Command punk-eval scores search quality with the embedding model selected by
// punkd's EMBEDDING_* variables. It is a development tool: it keeps its own
// test facts in memory and is not part of a release.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"

	"github.com/vss96/punk-records/internal/config"
	"github.com/vss96/punk-records/internal/embedder"
	"github.com/vss96/punk-records/internal/eval"
)

func main() {
	misses := flag.Bool("misses", false, "Also list each query whose fact did not come first, and each pair's similarity")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Stdout, *misses); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "punk-eval:", err)
		stop()
		os.Exit(1)
	}
}

// getenv hides punkd's listener and store settings, which are not used here, so
// a shell set up for punkd can't fail their validation.
func getenv(key string) string {
	if key == "DATABASE_URL" || strings.HasPrefix(key, "PUNK_") {
		return ""
	}
	return os.Getenv(key)
}

func run(ctx context.Context, w io.Writer, misses bool) error {
	cfg, err := config.ParseServerConfig(getenv)
	if err != nil {
		return err
	}
	if cfg.EmbeddingProvider == "localhash" {
		_, _ = fmt.Fprintln(os.Stderr, "punk-eval: localhash only matches words; set EMBEDDING_PROVIDER to score a real model")
	}
	emb, err := embedder.New(cfg.Embedder())
	if err != nil {
		return err
	}
	set, err := eval.Load()
	if err != nil {
		return err
	}
	runner, err := eval.NewRunner(ctx, set, emb)
	if err != nil {
		return err
	}
	return runner.WriteReport(ctx, w, misses)
}
