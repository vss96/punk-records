package embedder

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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

func cosineSim(a, b []float32) float64 {
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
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

	simRelated := cosineSim(v1, v2)
	simUnrelated := cosineSim(v1, v3)
	if simRelated <= simUnrelated {
		t.Fatalf("expected related similarity (%f) > unrelated similarity (%f)", simRelated, simUnrelated)
	}

	if _, err := p.Embed(ctx, "   ", TaskQuery); err == nil {
		t.Fatal("expected error for blank input")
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
	vec, err := p.Embed(context.Background(), "hello world", TaskDocument)
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if gotAuth != "Bearer sk-test" || gotModel != "text-embedding-3-small" || gotDim != 3 {
		t.Fatalf("unexpected request params: auth=%q model=%q dim=%d", gotAuth, gotModel, gotDim)
	}
	if len(vec) != 3 {
		t.Fatalf("got len %d, want 3", len(vec))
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

	p, err := NewOllama("http://ollama.mock", "nomic-embed-text", 2, httpClient)
	if err != nil {
		t.Fatalf("NewOllama: %v", err)
	}
	vec, err := p.Embed(context.Background(), "local fact", TaskDocument)
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if len(vec) != 2 {
		t.Fatalf("got len %d, want 2", len(vec))
	}
}

type fixedProvider struct{ vec []float32 }

func (fixedProvider) Name() string    { return "fixed" }
func (fixedProvider) Model() string   { return "fixed-v1" }
func (fixedProvider) Dimensions() int { return 3 }
func (p fixedProvider) Embed(context.Context, string, TaskType) ([]float32, error) {
	return p.vec, nil
}

func TestEmbedRejectsInvalidProviderOutput(t *testing.T) {
	for name, vec := range map[string][]float32{
		"zero":      {0, 0, 0},
		"empty":     {},
		"wrong dim": {1, 0},
	} {
		if _, err := Embed(context.Background(), fixedProvider{vec}, "x", TaskQuery); err == nil {
			t.Errorf("%s vector: expected error", name)
		}
	}
	emb, err := Embed(context.Background(), fixedProvider{[]float32{1, 2, 3}}, "x", TaskQuery)
	if err != nil {
		t.Fatalf("valid vector: %v", err)
	}
	if emb.Model() != "fixed-v1" || emb.Dim() != 3 {
		t.Fatalf("got model %q dim %d", emb.Model(), emb.Dim())
	}
}
