package embedder

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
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
	// Concurrency is how many texts of a batch to embed at once.
	Concurrency() int
	Embed(ctx context.Context, text string, taskType TaskType) (domain.Embedding, error)
}

// rawProvider is the internal seam each backend (OpenAI, Gemini, Ollama,
// localhash) implements: it only fetches a vector for non-blank text.
// wrapProvider adds the shared checks that make it an Embedder.
type rawProvider interface {
	name() string
	model() string
	dimensions() int
	concurrency() int
	embed(ctx context.Context, text string, task TaskType) ([]float32, error)
}

// hostedConcurrency suits a hosted API, where nearly all the time is spent
// waiting on the network.
const hostedConcurrency = 8

type validatedEmbedder struct {
	p rawProvider
}

func wrapProvider(p rawProvider) Embedder { return validatedEmbedder{p: p} }

func (e validatedEmbedder) Name() string     { return e.p.name() }
func (e validatedEmbedder) Model() string    { return e.p.model() }
func (e validatedEmbedder) Dimensions() int  { return e.p.dimensions() }
func (e validatedEmbedder) Concurrency() int { return e.p.concurrency() }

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
// returns the response status and body (capped at 4 MiB). A rate-limited (429)
// request is tried again only if ctx allows it (RetryRateLimits). Transport
// errors are wrapped with the provider name; the endpoint never carries credentials, so
// the error text is safe to show to API clients.
func postJSON(ctx context.Context, client *http.Client, provider, endpoint string, headers map[string]string, reqBody any) (int, []byte, error) {
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return 0, nil, err
	}
	retries := 0
	if ctx.Value(retryKey{}) != nil {
		retries = maxRateLimitRetries
	}
	for attempt := 0; ; attempt++ {
		status, header, raw, err := postOnce(ctx, client, provider, endpoint, headers, payload)
		if err != nil || status != http.StatusTooManyRequests || attempt == retries {
			return status, raw, err
		}
		select {
		case <-ctx.Done():
			return 0, nil, fmt.Errorf("%s embed request failed: %w", provider, ctx.Err())
		case <-time.After(retryDelay(header.Get("Retry-After"), attempt)):
		}
	}
}

const (
	maxRateLimitRetries = 3
	maxRetryDelay       = 10 * time.Second
)

type retryKey struct{}

// RetryRateLimits returns a context under which a request the provider
// rate-limits is tried again a few times. That can take half a minute, so it is
// for batches, not for a search or a single store that someone is waiting for.
func RetryRateLimits(ctx context.Context) context.Context {
	return context.WithValue(ctx, retryKey{}, true)
}

// retryDelay is how long to wait after a rate-limited attempt, counted from 0:
// what the provider asked for, up to maxRetryDelay, or 1, 2, then 4 seconds.
func retryDelay(retryAfter string, attempt int) time.Duration {
	if s, err := strconv.Atoi(strings.TrimSpace(retryAfter)); err == nil && s >= 0 {
		return min(time.Duration(min(s, 3600))*time.Second, maxRetryDelay)
	}
	return time.Second << attempt
}

func postOnce(ctx context.Context, client *http.Client, provider, endpoint string, headers map[string]string, payload []byte) (int, http.Header, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("%s embed request failed: %w", provider, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return 0, nil, nil, fmt.Errorf("read %s response: %w", provider, err)
	}
	return resp.StatusCode, resp.Header, raw, nil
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
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.MaxIdleConnsPerHost = 16 // a batch of facts reuses its connections
		httpClient = &http.Client{Timeout: 30 * time.Second, Transport: transport}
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
