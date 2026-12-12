package embedder

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/vss96/punk-records/internal/config"
	"github.com/vss96/punk-records/internal/domain"
)

// TaskType distinguishes storage indexing vs retrieval query embeddings for asymmetric models.
type TaskType string

const (
	TaskDocument TaskType = "document"
	TaskQuery    TaskType = "query"
)

// Provider generates vector embeddings for text.
type Provider interface {
	Name() string
	Model() string
	Dimensions() int
	Embed(ctx context.Context, text string, taskType TaskType) ([]float32, error)
}

// Embed asks p to embed text and returns the result as a validated
// domain.Embedding of p's model and dimensions. It is the one place provider
// output is checked, so no caller ever sees an empty, non-finite, zero-length,
// or wrongly sized vector.
func Embed(ctx context.Context, p Provider, text string, task TaskType) (domain.Embedding, error) {
	vec, err := p.Embed(ctx, text, task)
	if err != nil {
		return domain.Embedding{}, fmt.Errorf("%s embedding: %w", p.Name(), err)
	}
	emb, err := domain.NewEmbedding(p.Model(), vec, p.Dimensions())
	if err != nil {
		return domain.Embedding{}, fmt.Errorf("%s embedding: %w", p.Name(), err)
	}
	return emb, nil
}

// NewFromConfig builds the configured embedding Provider.
func NewFromConfig(cfg config.ServerConfig) (Provider, error) {
	httpClient := &http.Client{Timeout: 30 * time.Second}
	switch strings.ToLower(strings.TrimSpace(cfg.EmbeddingProvider)) {
	case "", "localhash":
		return NewLocalHash(cfg.EmbeddingDimensions), nil
	case "openai":
		return NewOpenAI(cfg.OpenAIAPIKey, cfg.OpenAIBaseURL, cfg.EmbeddingModel, cfg.EmbeddingDimensions, httpClient)
	case "gemini":
		return NewGemini(cfg.GeminiAPIKey, cfg.GeminiBaseURL, cfg.EmbeddingModel, cfg.EmbeddingDimensions, httpClient)
	case "ollama":
		return NewOllama(cfg.OllamaURL, cfg.EmbeddingModel, cfg.EmbeddingDimensions, httpClient)
	default:
		return nil, fmt.Errorf("unknown embedding provider %q (supported: localhash, openai, gemini, ollama)", cfg.EmbeddingProvider)
	}
}
