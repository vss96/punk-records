package embedder

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

const (
	defaultOpenAIModel = "text-embedding-3-small"
	defaultOpenAIDim   = 1536
)

// openAI embeds text using OpenAI's /v1/embeddings endpoint.
type openAI struct {
	apiKey     string
	baseURL    string
	mdl        string
	dims       int
	customDim  bool
	httpClient *http.Client
}

// NewOpenAI constructs an OpenAI embedder.
func NewOpenAI(apiKey, baseURL, model string, dimensions int, client *http.Client) (Embedder, error) {
	if strings.TrimSpace(apiKey) == "" {
		return nil, fmt.Errorf("OPENAI_API_KEY is required for openai embedding provider")
	}
	if strings.TrimSpace(baseURL) == "" {
		baseURL = "https://api.openai.com"
	}
	if strings.TrimSpace(model) == "" {
		model = defaultOpenAIModel
	}
	customDim := dimensions > 0
	if dimensions <= 0 {
		dimensions = defaultOpenAIDim
	}
	if client == nil {
		client = http.DefaultClient
	}
	return wrapProvider(&openAI{
		apiKey:     apiKey,
		baseURL:    strings.TrimRight(baseURL, "/"),
		mdl:        model,
		dims:       dimensions,
		customDim:  customDim,
		httpClient: client,
	}), nil
}

func (p *openAI) name() string     { return "openai" }
func (p *openAI) model() string    { return p.mdl }
func (p *openAI) dimensions() int  { return p.dims }
func (p *openAI) concurrency() int { return hostedConcurrency }

type openAIEmbedRequest struct {
	Input      string `json:"input"`
	Model      string `json:"model"`
	Dimensions int    `json:"dimensions,omitempty"`
}

type openAIEmbedResponse struct {
	Data []struct {
		Embedding []float32 `json:"embedding"`
	} `json:"data"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func (p *openAI) embed(ctx context.Context, text string, _ TaskType) ([]float32, error) {
	reqBody := openAIEmbedRequest{Input: text, Model: p.mdl}
	if p.customDim {
		reqBody.Dimensions = p.dims
	}
	status, raw, err := postJSON(ctx, p.httpClient, "openai", p.baseURL+"/v1/embeddings",
		map[string]string{"Authorization": "Bearer " + p.apiKey}, reqBody)
	if err != nil {
		return nil, err
	}

	var parsed openAIEmbedResponse
	if err := json.Unmarshal(raw, &parsed); err != nil && status < 400 {
		return nil, fmt.Errorf("decode openai response: %w", err)
	}
	if status >= 400 {
		if parsed.Error != nil && parsed.Error.Message != "" {
			return nil, fmt.Errorf("openai API error (%d): %s", status, parsed.Error.Message)
		}
		return nil, fmt.Errorf("openai API error (%d): %s", status, strings.TrimSpace(string(raw)))
	}
	if len(parsed.Data) == 0 {
		return nil, fmt.Errorf("openai API returned empty embedding data")
	}
	return parsed.Data[0].Embedding, nil
}
