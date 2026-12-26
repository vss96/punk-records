package embedder

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/vss96/punk-records/internal/domain"
)

// TaskType distinguishes storage indexing vs retrieval query embeddings for asymmetric models.
type TaskType string

const (
	TaskDocument TaskType = "document"
	TaskQuery    TaskType = "query"
)

// Embedder turns text into a validated domain.Embedding of its configured
// model and dimensions. Every Embedder checks its output, so no caller ever
// sees an empty, non-finite, zero-length, or wrongly sized vector. Blank text
// is domain.ErrInvalidInput, and a provider that can't be reached, refuses
// the request, or returns such a vector is domain.ErrEmbeddingFailed.
type Embedder interface {
	Name() string
	Model() string
	Dimensions() int
	Embed(ctx context.Context, text string, taskType TaskType) (domain.Embedding, error)
}

// rawProvider is the internal seam each backend (OpenAI, Gemini, Ollama,
// localhash) implements: it only fetches a vector for non-blank text.
// wrapProvider adds the shared checks that make it an Embedder.
type rawProvider interface {
	name() string
	model() string
	dimensions() int
	embed(ctx context.Context, text string, task TaskType) ([]float32, error)
}

type validatedEmbedder struct {
	p rawProvider
}

func wrapProvider(p rawProvider) Embedder { return validatedEmbedder{p: p} }

func (e validatedEmbedder) Name() string    { return e.p.name() }
func (e validatedEmbedder) Model() string   { return e.p.model() }
func (e validatedEmbedder) Dimensions() int { return e.p.dimensions() }

func (e validatedEmbedder) Embed(ctx context.Context, text string, task TaskType) (domain.Embedding, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return domain.Embedding{}, fmt.Errorf("%s embedding: cannot embed empty text: %w", e.p.name(), domain.ErrInvalidInput)
	}
	vec, err := e.p.embed(ctx, text, task)
	if err != nil {
		if ctx.Err() != nil { // the caller gave up, so it says nothing about the provider
			return domain.Embedding{}, fmt.Errorf("%s embedding: %w", e.p.name(), err)
		}
		return domain.Embedding{}, fmt.Errorf("%s: %w: %w", e.p.name(), domain.ErrEmbeddingFailed, err)
	}
	emb, err := domain.NewEmbedding(e.p.model(), vec, e.p.dimensions())
	if err != nil {
		return domain.Embedding{}, fmt.Errorf("%s: %w: %w", e.p.name(), domain.ErrEmbeddingFailed, err)
	}
	return emb, nil
}

// postJSON POSTs reqBody as JSON to endpoint with the given extra headers and
// returns the response status and body (capped at 4 MiB). Transport errors are
// wrapped with the provider name; the endpoint never carries credentials, so
// the error text is safe to show to API clients.
func postJSON(ctx context.Context, client *http.Client, provider, endpoint string, headers map[string]string, reqBody any) (int, []byte, error) {
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("%s embed request failed: %w", provider, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return 0, nil, fmt.Errorf("read %s response: %w", provider, err)
	}
	return resp.StatusCode, raw, nil
}

// Config selects and configures an Embedder.
type Config struct {
	Provider      string // "localhash" (default), "openai", "gemini", "ollama"
	Model         string
	Dimensions    int
	OpenAIAPIKey  string
	OpenAIBaseURL string
	GeminiAPIKey  string
	GeminiBaseURL string
	OllamaURL     string
	// DisableOllamaTaskPrompts sends Ollama text without the model's query or
	// document prompt, as releases before ADR-0013 did, so facts stored then
	// stay searchable.
	DisableOllamaTaskPrompts bool
	HTTPClient               *http.Client // nil means a client with a 30s timeout
}

// New builds the configured Embedder.
func New(cfg Config) (Embedder, error) {
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Provider)) {
	case "", "localhash":
		return NewLocalHash(cfg.Dimensions), nil
	case "openai":
		return NewOpenAI(cfg.OpenAIAPIKey, cfg.OpenAIBaseURL, cfg.Model, cfg.Dimensions, httpClient)
	case "gemini":
		return NewGemini(cfg.GeminiAPIKey, cfg.GeminiBaseURL, cfg.Model, cfg.Dimensions, httpClient)
	case "ollama":
		return NewOllama(cfg.OllamaURL, cfg.Model, cfg.Dimensions, !cfg.DisableOllamaTaskPrompts, httpClient)
	default:
		return nil, fmt.Errorf("unknown embedding provider %q (supported: localhash, openai, gemini, ollama)", cfg.Provider)
	}
}
