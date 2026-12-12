package embedder

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/vss96/punk-records/internal/config"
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

// ValidateVector verifies a vector is non-empty, matches expectedDim (if > 0), contains only finite floats,
// and has a non-zero L2 norm (pgvector cosine distance produces NaN on zero vectors).
func ValidateVector(vec []float32, expectedDim int) error {
	if len(vec) == 0 {
		return fmt.Errorf("embedding vector is empty")
	}
	if expectedDim > 0 && len(vec) != expectedDim {
		return fmt.Errorf("embedding dimension mismatch: got %d, want %d", len(vec), expectedDim)
	}
	var sumSq float64
	for i, v := range vec {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return fmt.Errorf("embedding contains non-finite value at index %d", i)
		}
		sumSq += float64(v) * float64(v)
	}
	if sumSq == 0 {
		return fmt.Errorf("embedding vector has zero L2 norm")
	}
	return nil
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
