package embedder

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const (
	defaultOllamaModel = "nomic-embed-text"
	defaultOllamaDim   = 768
)

// Ollama embeds text using a local or remote Ollama /api/embed server.
type Ollama struct {
	baseURL    string
	model      string
	dimensions int
	client     *http.Client
}

// NewOllama constructs an Ollama embedding provider.
func NewOllama(baseURL, model string, dimensions int, client *http.Client) (*Ollama, error) {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = "http://localhost:11434"
	}
	if strings.TrimSpace(model) == "" {
		model = defaultOllamaModel
	}
	if dimensions <= 0 {
		dimensions = defaultOllamaDim
	}
	if client == nil {
		client = http.DefaultClient
	}
	return &Ollama{
		baseURL:    strings.TrimRight(baseURL, "/"),
		model:      model,
		dimensions: dimensions,
		client:     client,
	}, nil
}

func (p *Ollama) Name() string    { return "ollama" }
func (p *Ollama) Model() string   { return p.model }
func (p *Ollama) Dimensions() int { return p.dimensions }

type ollamaEmbedRequest struct {
	Model string `json:"model"`
	Input string `json:"input"`
}

type ollamaEmbedResponse struct {
	Embeddings [][]float32 `json:"embeddings"`
	Error      string      `json:"error,omitempty"`
}

func (p *Ollama) Embed(ctx context.Context, text string, _ TaskType) ([]float32, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, fmt.Errorf("cannot embed empty text")
	}

	payload, err := json.Marshal(ollamaEmbedRequest{
		Model: p.model,
		Input: text,
	})
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/api/embed", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ollama embed request failed: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("read ollama response: %w", err)
	}

	var parsed ollamaEmbedResponse
	if err := json.Unmarshal(raw, &parsed); err != nil && resp.StatusCode < 400 {
		return nil, fmt.Errorf("decode ollama response: %w", err)
	}
	if resp.StatusCode >= 400 {
		if parsed.Error != "" {
			return nil, fmt.Errorf("ollama API error (%d): %s", resp.StatusCode, parsed.Error)
		}
		return nil, fmt.Errorf("ollama API error (%d): %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if len(parsed.Embeddings) == 0 {
		return nil, fmt.Errorf("ollama API returned empty embeddings")
	}
	vec := parsed.Embeddings[0]
	if err := ValidateVector(vec, p.dimensions); err != nil {
		return nil, err
	}
	return vec, nil
}
