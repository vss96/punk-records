package embedder

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

const (
	defaultOllamaModel = "nomic-embed-text"
	defaultOllamaDim   = 768
)

// ollama embeds text using a local or remote Ollama /api/embed server.
type ollama struct {
	baseURL    string
	mdl        string
	dims       int
	httpClient *http.Client
}

// NewOllama constructs an Ollama embedder.
func NewOllama(baseURL, model string, dimensions int, client *http.Client) (Embedder, error) {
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
	return wrapProvider(&ollama{
		baseURL:    strings.TrimRight(baseURL, "/"),
		mdl:        model,
		dims:       dimensions,
		httpClient: client,
	}), nil
}

func (p *ollama) name() string    { return "ollama" }
func (p *ollama) model() string   { return p.mdl }
func (p *ollama) dimensions() int { return p.dims }

type ollamaEmbedRequest struct {
	Model string `json:"model"`
	Input string `json:"input"`
}

type ollamaEmbedResponse struct {
	Embeddings [][]float32 `json:"embeddings"`
	Error      string      `json:"error,omitempty"`
}

func (p *ollama) embed(ctx context.Context, text string, _ TaskType) ([]float32, error) {
	status, raw, err := postJSON(ctx, p.httpClient, "ollama", p.baseURL+"/api/embed", nil,
		ollamaEmbedRequest{Model: p.mdl, Input: text})
	if err != nil {
		return nil, err
	}

	var parsed ollamaEmbedResponse
	if err := json.Unmarshal(raw, &parsed); err != nil && status < 400 {
		return nil, fmt.Errorf("decode ollama response: %w", err)
	}
	if status >= 400 {
		if parsed.Error != "" {
			return nil, fmt.Errorf("ollama API error (%d): %s", status, parsed.Error)
		}
		return nil, fmt.Errorf("ollama API error (%d): %s", status, strings.TrimSpace(string(raw)))
	}
	if len(parsed.Embeddings) == 0 {
		return nil, fmt.Errorf("ollama API returned empty embeddings")
	}
	return parsed.Embeddings[0], nil
}
