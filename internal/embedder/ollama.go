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
		dimensions = defaultOllamaDimForModel(model)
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

// defaultOllamaDimForModel returns the native output dimension for well-known
// Ollama embedding models when EMBEDDING_DIMENSIONS is not explicitly set.
func defaultOllamaDimForModel(model string) int {
	ref := strings.ToLower(strings.TrimSpace(model))
	if at := strings.IndexByte(ref, '@'); at >= 0 {
		ref = ref[:at]
	}
	if slash := strings.LastIndexByte(ref, '/'); slash >= 0 {
		ref = ref[slash+1:]
	}
	base, tag, _ := strings.Cut(ref, ":")

	switch base {
	case "all-minilm":
		return 384
	case "snowflake-arctic-embed":
		switch tag {
		case "s", "xs", "22m", "33m":
			return 384
		case "m", "m-long", "110m", "137m":
			return 768
		default:
			return 1024
		}
	case "snowflake-arctic-embed2", "mxbai-embed-large", "bge-m3":
		return 1024
	case "qwen3-embedding":
		switch tag {
		case "4b":
			return 2560
		case "8b":
			return 4096
		default:
			return 1024
		}
	case "nomic-embed-text", "nomic-embed-text-v2-moe", "embeddinggemma":
		return 768
	default:
		return defaultOllamaDim
	}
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
