package embedder

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/vss96/punk-records/internal/domain"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func newHandlerClient(h http.HandlerFunc) *http.Client {
	return &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, r)
			return rec.Result(), nil
		}),
	}
}

func TestLocalHashSimilarity(t *testing.T) {
	p := NewLocalHash(256)
	ctx := context.Background()

	v1, err := p.Embed(ctx, "payments postgres pool timeout is 5 seconds", TaskDocument)
	if err != nil {
		t.Fatalf("embed v1: %v", err)
	}
	v2, err := p.Embed(ctx, "postgres connection pool timeout in payments service", TaskQuery)
	if err != nil {
		t.Fatalf("embed v2: %v", err)
	}
	v3, err := p.Embed(ctx, "quarterly marketing newsletter design assets", TaskDocument)
	if err != nil {
		t.Fatalf("embed v3: %v", err)
	}

	simRelated := v1.CosineSimilarity(v2)
	simUnrelated := v1.CosineSimilarity(v3)
	if simRelated <= simUnrelated {
		t.Fatalf("expected related similarity (%f) > unrelated similarity (%f)", simRelated, simUnrelated)
	}
	if v1.Model() != "localhash-v1-256" || v1.Dim() != 256 {
		t.Fatalf("got model %q dim %d", v1.Model(), v1.Dim())
	}
}

func TestBlankTextIsInvalidInput(t *testing.T) {
	for name, e := range map[string]Embedder{
		"localhash": NewLocalHash(8),
		"fixed":     wrapProvider(fixedProvider{vec: []float32{1, 2, 3}}),
	} {
		for _, text := range []string{"", "   ", "\n\t"} {
			if _, err := e.Embed(context.Background(), text, TaskQuery); !errors.Is(err, domain.ErrInvalidInput) {
				t.Errorf("%s: Embed(%q) = %v, want ErrInvalidInput", name, text, err)
			}
		}
	}
}

func TestProviderFailureIsErrEmbeddingFailed(t *testing.T) {
	p, err := NewOllama("", "", 0, true, newHandlerClient(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"error":"model not found"}`, http.StatusNotFound)
	}))
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Embed(context.Background(), "hello", TaskQuery)
	if !errors.Is(err, domain.ErrEmbeddingFailed) || !strings.Contains(err.Error(), "model not found") {
		t.Errorf("Embed = %v, want ErrEmbeddingFailed with the provider's reason", err)
	}
	// A caller that gave up says nothing about the provider.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.Embed(ctx, "hello", TaskQuery); errors.Is(err, domain.ErrEmbeddingFailed) {
		t.Errorf("Embed after cancel = %v, want no ErrEmbeddingFailed", err)
	}
}

func TestRateLimitedBatchIsRetried(t *testing.T) {
	calls, limited := 0, 2
	p, err := NewOllama("", "", 3, true, newHandlerClient(func(w http.ResponseWriter, _ *http.Request) {
		if calls++; calls <= limited {
			w.Header().Set("Retry-After", "0")
			http.Error(w, `{"error":"slow down"}`, http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(`{"embeddings":[[1,2,3]]}`))
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Embed(context.Background(), "hello", TaskQuery); !errors.Is(err, domain.ErrEmbeddingFailed) || calls != 1 {
		t.Errorf("Embed for a search = %v after %d calls, want it to fail at once", err, calls)
	}
	ctx := RetryRateLimits(context.Background())
	calls = 0
	if _, err := p.Embed(ctx, "hello", TaskDocument); err != nil || calls != 3 {
		t.Errorf("Embed = %v after %d calls, want success on the third", err, calls)
	}
	calls, limited = 0, 100
	if _, err := p.Embed(ctx, "hello", TaskDocument); !errors.Is(err, domain.ErrEmbeddingFailed) || calls != maxRateLimitRetries+1 {
		t.Errorf("Embed = %v after %d calls, want it to give up after %d retries", err, calls, maxRateLimitRetries)
	}
	for _, tc := range []struct {
		header  string
		attempt int
		want    time.Duration
	}{{"", 0, time.Second}, {"", 2, 4 * time.Second}, {"2", 0, 2 * time.Second}, {"99999999999", 0, maxRetryDelay}, {"Fri, 25 Dec 2026 00:00:00 GMT", 1, 2 * time.Second}} {
		if got := retryDelay(tc.header, tc.attempt); got != tc.want {
			t.Errorf("retryDelay(%q, %d) = %v, want %v", tc.header, tc.attempt, got, tc.want)
		}
	}
}

func TestOpenAIProvider(t *testing.T) {
	var gotAuth string
	var gotModel string
	var gotDim int

	httpClient := newHandlerClient(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		gotAuth = r.Header.Get("Authorization")
		var body openAIEmbedRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		gotModel = body.Model
		gotDim = body.Dimensions
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"embedding": []float32{0.6, 0.8, 0.0}},
			},
		})
	})

	p, err := NewOpenAI("sk-test", "http://openai.mock", "text-embedding-3-small", 3, httpClient)
	if err != nil {
		t.Fatalf("NewOpenAI: %v", err)
	}
	emb, err := p.Embed(context.Background(), "hello world", TaskDocument)
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if gotAuth != "Bearer sk-test" || gotModel != "text-embedding-3-small" || gotDim != 3 {
		t.Fatalf("unexpected request params: auth=%q model=%q dim=%d", gotAuth, gotModel, gotDim)
	}
	if emb.Dim() != 3 || emb.Model() != "text-embedding-3-small" {
		t.Fatalf("got dim %d model %q, want 3 text-embedding-3-small", emb.Dim(), emb.Model())
	}
}

func TestGeminiProvider(t *testing.T) {
	var gotTaskType string
	var gotDim int

	httpClient := newHandlerClient(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") != "gm-key" {
			t.Fatalf("missing x-goog-api-key header")
		}
		if strings.Contains(r.URL.String(), "gm-key") {
			t.Fatalf("API key leaked into request URL %s", r.URL)
		}
		var body geminiEmbedRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		gotTaskType = body.TaskType
		gotDim = body.OutputDimensionality
		_ = json.NewEncoder(w).Encode(map[string]any{
			"embedding": map[string]any{
				"values": []float32{0.1, 0.2, 0.3, 0.4},
			},
		})
	})

	p, err := NewGemini("gm-key", "http://gemini.mock", "gemini-embedding-001", 4, httpClient)
	if err != nil {
		t.Fatalf("NewGemini: %v", err)
	}
	if _, err := p.Embed(context.Background(), "find deploy steps", TaskQuery); err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if gotTaskType != "RETRIEVAL_QUERY" || gotDim != 4 {
		t.Fatalf("unexpected request: taskType=%q dim=%d", gotTaskType, gotDim)
	}
}

// A failed request's error reaches API clients in 500 responses, so it must never carry the key.
func TestGeminiErrorsDoNotLeakAPIKey(t *testing.T) {
	failing := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("connection refused")
	})}
	p, err := NewGemini("gm-secret-key", "http://gemini.mock", "gemini-embedding-001", 4, failing)
	if err != nil {
		t.Fatalf("NewGemini: %v", err)
	}
	_, err = p.Embed(context.Background(), "find deploy steps", TaskQuery)
	if err == nil || strings.Contains(err.Error(), "gm-secret-key") {
		t.Fatalf("Embed error %q leaks the API key", err)
	}
}

func TestOllamaProvider(t *testing.T) {
	httpClient := newHandlerClient(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/embed" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"embeddings": [][]float32{{0.5, 0.5}},
		})
	})

	p, err := NewOllama("http://ollama.mock", "nomic-embed-text", 2, true, httpClient)
	if err != nil {
		t.Fatalf("NewOllama: %v", err)
	}
	emb, err := p.Embed(context.Background(), "local fact", TaskDocument)
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if emb.Dim() != 2 {
		t.Fatalf("got dim %d, want 2", emb.Dim())
	}
}

// TestOllamaTaskPrompts checks the text each task sends to Ollama and the
// model name its embeddings are stored under (ADR-0013).
func TestOllamaTaskPrompts(t *testing.T) {
	cases := []struct {
		name      string
		model     string
		prompts   bool
		wantLabel string
		wantQuery string
		wantDoc   string
	}{
		{"nomic", "nomic-embed-text", true, "nomic-embed-text+prompts-v1", "search_query: pool size", "search_document: pool size"},
		{"nomic tagged and namespaced", "registry.ollama.ai/library/Nomic-Embed-Text:v1.5", true,
			"registry.ollama.ai/library/Nomic-Embed-Text:v1.5+prompts-v1", "search_query: pool size", "search_document: pool size"},
		{"query-only prompt", "mxbai-embed-large:335m", true, "mxbai-embed-large:335m+prompts-v1",
			"Represent this sentence for searching relevant passages: pool size", "pool size"},
		{"embeddinggemma", "embeddinggemma", true, "embeddinggemma+prompts-v1",
			"task: search result | query: pool size", "title: none | text: pool size"},
		{"qwen3", "qwen3-embedding:0.6b", true, "qwen3-embedding:0.6b+prompts-v1",
			"Instruct: Given a web search query, retrieve relevant passages that answer the query\nQuery:pool size", "pool size"},
		{"pinned by digest", "nomic-embed-text@sha256:0a109f422b47", true, "nomic-embed-text@sha256:0a109f422b47+prompts-v1",
			"search_query: pool size", "search_document: pool size"},
		{"nomic v2", "nomic-embed-text-v2-moe", true, "nomic-embed-text-v2-moe+prompts-v1", "search_query: pool size", "search_document: pool size"},
		{"arctic embed 2", "snowflake-arctic-embed2:568m", true, "snowflake-arctic-embed2:568m+prompts-v1", "query: pool size", "pool size"},
		{"symmetric model", "all-minilm", true, "all-minilm", "pool size", "pool size"},
		{"lookalike name", "nomic-embed-text-v1.5-custom", true, "nomic-embed-text-v1.5-custom", "pool size", "pool size"},
		{"hugging face repo named like a listed model", "hf.co/acme/nomic-embed-text:Q4_K_M", true,
			"hf.co/acme/nomic-embed-text:Q4_K_M", "pool size", "pool size"},
		{"hugging face long host", "huggingface.co/acme/Nomic-Embed-Text", true,
			"huggingface.co/acme/Nomic-Embed-Text", "pool size", "pool size"},
		{"prompts disabled", "nomic-embed-text", false, "nomic-embed-text", "pool size", "pool size"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotModel, gotInput string
			client := newHandlerClient(func(w http.ResponseWriter, r *http.Request) {
				var req ollamaEmbedRequest
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Fatalf("decode request: %v", err)
				}
				gotModel, gotInput = req.Model, req.Input
				_ = json.NewEncoder(w).Encode(map[string]any{"embeddings": [][]float32{{0.6, 0.8}}})
			})
			p, err := NewOllama("http://ollama.mock", tc.model, 2, tc.prompts, client)
			if err != nil {
				t.Fatalf("NewOllama: %v", err)
			}
			if p.Model() != tc.wantLabel {
				t.Errorf("Model() = %q, want %q", p.Model(), tc.wantLabel)
			}
			for task, want := range map[TaskType]string{TaskQuery: tc.wantQuery, TaskDocument: tc.wantDoc} {
				emb, err := p.Embed(context.Background(), "  pool size ", task)
				if err != nil {
					t.Fatalf("Embed %s: %v", task, err)
				}
				if gotInput != want {
					t.Errorf("%s input = %q, want %q", task, gotInput, want)
				}
				// Ollama always gets the model it runs, never the stored label.
				if gotModel != tc.model {
					t.Errorf("%s request model = %q, want %q", task, gotModel, tc.model)
				}
				if emb.Model() != tc.wantLabel {
					t.Errorf("%s embedding model = %q, want %q", task, emb.Model(), tc.wantLabel)
				}
			}
		})
	}
}

func TestNewPassesOllamaTaskPromptsSetting(t *testing.T) {
	on, err := New(Config{Provider: "ollama"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if want := defaultOllamaModel + promptsLabelSuffix; on.Model() != want {
		t.Errorf("default ollama Model() = %q, want %q", on.Model(), want)
	}
	off, err := New(Config{Provider: "ollama", DisableOllamaTaskPrompts: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if off.Model() != defaultOllamaModel {
		t.Errorf("ollama without task prompts Model() = %q, want %q", off.Model(), defaultOllamaModel)
	}
}

func TestOllamaDefaultDimensionsByModel(t *testing.T) {
	cases := []struct {
		model string
		want  int
	}{
		{"", 768},
		{"nomic-embed-text", 768},
		{"nomic-embed-text:latest", 768},
		{"all-minilm", 384},
		{"all-minilm:l6-v2", 384},
		{"snowflake-arctic-embed:s", 384},
		{"snowflake-arctic-embed:m", 768},
		{"snowflake-arctic-embed", 1024},
		{"embeddinggemma", 768},
		{"qwen3-embedding:0.6b", 1024},
		{"mxbai-embed-large", 1024},
		{"bge-m3", 1024},
		{"custom-unknown-model", 768},
	}
	for _, tc := range cases {
		e, err := NewOllama("http://ollama.mock", tc.model, 0, true, nil)
		if err != nil {
			t.Fatalf("NewOllama(%q): %v", tc.model, err)
		}
		if e.Dimensions() != tc.want {
			t.Errorf("NewOllama(%q).Dimensions() = %d, want %d", tc.model, e.Dimensions(), tc.want)
		}
	}
}

type fixedProvider struct{ vec []float32 }

func (fixedProvider) name() string     { return "fixed" }
func (fixedProvider) model() string    { return "fixed-v1" }
func (fixedProvider) dimensions() int  { return 3 }
func (fixedProvider) concurrency() int { return 1 }
func (p fixedProvider) embed(context.Context, string, TaskType) ([]float32, error) {
	return p.vec, nil
}

func TestEmbedRejectsInvalidProviderOutput(t *testing.T) {
	for name, vec := range map[string][]float32{
		"zero":      {0, 0, 0},
		"empty":     {},
		"wrong dim": {1, 0},
	} {
		if _, err := wrapProvider(fixedProvider{vec}).Embed(context.Background(), "x", TaskQuery); !errors.Is(err, domain.ErrEmbeddingFailed) {
			t.Errorf("%s vector: got %v, want ErrEmbeddingFailed", name, err)
		}
	}
	emb, err := wrapProvider(fixedProvider{[]float32{1, 2, 3}}).Embed(context.Background(), "x", TaskQuery)
	if err != nil {
		t.Fatalf("valid vector: %v", err)
	}
	if emb.Model() != "fixed-v1" || emb.Dim() != 3 {
		t.Fatalf("got model %q dim %d", emb.Model(), emb.Dim())
	}
}

func TestNewSelectsProvider(t *testing.T) {
	cases := []struct {
		cfg  Config
		name string
	}{
		{Config{}, "localhash"},
		{Config{Provider: " LocalHash ", Dimensions: 16}, "localhash"},
		{Config{Provider: "openai", OpenAIAPIKey: "sk-x"}, "openai"},
		{Config{Provider: "gemini", GeminiAPIKey: "gm-x"}, "gemini"},
		{Config{Provider: "ollama"}, "ollama"},
	}
	for _, c := range cases {
		e, err := New(c.cfg)
		if err != nil || e.Name() != c.name {
			t.Errorf("New(%+v) = %v, %v; want a %s embedder", c.cfg, e, err, c.name)
		}
	}
	if _, err := New(Config{Provider: "openai"}); err == nil {
		t.Error("openai without an API key: expected error")
	}
	if _, err := New(Config{Provider: "carrier-pigeon"}); err == nil {
		t.Error("unknown provider: expected error")
	}
}
