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
	defaultOpenAIModel = "text-embedding-3-small"
	defaultOpenAIDim   = 1536
)

// OpenAI embeds text using OpenAI's /v1/embeddings endpoint.
type OpenAI struct {
	apiKey     string
	baseURL    string
	model      string
	dimensions int
	customDim  bool
	client     *http.Client
}

// NewOpenAI constructs an OpenAI embedding provider.
func NewOpenAI(apiKey, baseURL, model string, dimensions int, client *http.Client) (*OpenAI, error) {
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
	return &OpenAI{
		apiKey:     apiKey,
		baseURL:    strings.TrimRight(baseURL, "/"),
		model:      model,
		dimensions: dimensions,
		customDim:  customDim,
		client:     client,
	}, nil
}

func (p *OpenAI) Name() string    { return "openai" }
func (p *OpenAI) Model() string   { return p.model }
func (p *OpenAI) Dimensions() int { return p.dimensions }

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

func (p *OpenAI) Embed(ctx context.Context, text string, _ TaskType) ([]float32, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, fmt.Errorf("cannot embed empty text")
	}

	reqBody := openAIEmbedRequest{
		Input: text,
		Model: p.model,
	}
	if p.customDim {
		reqBody.Dimensions = p.dimensions
	}

	payload, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/v1/embeddings", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+p.apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("openai embed request failed: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("read openai response: %w", err)
	}

	var parsed openAIEmbedResponse
	if err := json.Unmarshal(raw, &parsed); err != nil && resp.StatusCode < 400 {
		return nil, fmt.Errorf("decode openai response: %w", err)
	}
	if resp.StatusCode >= 400 {
		if parsed.Error != nil && parsed.Error.Message != "" {
			return nil, fmt.Errorf("openai API error (%d): %s", resp.StatusCode, parsed.Error.Message)
		}
		return nil, fmt.Errorf("openai API error (%d): %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if len(parsed.Data) == 0 {
		return nil, fmt.Errorf("openai API returned empty embedding data")
	}
	vec := parsed.Data[0].Embedding
	if err := ValidateVector(vec, p.dimensions); err != nil {
		return nil, err
	}
	return vec, nil
}
