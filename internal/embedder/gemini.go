package embedder

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const (
	defaultGeminiModel = "gemini-embedding-001"
	defaultGeminiDim   = 768
)

// Gemini embeds text using Google Gemini's embedContent REST API.
type Gemini struct {
	apiKey     string
	baseURL    string
	model      string
	dimensions int
	client     *http.Client
}

// NewGemini constructs a Gemini embedding provider.
func NewGemini(apiKey, baseURL, model string, dimensions int, client *http.Client) (*Gemini, error) {
	if strings.TrimSpace(apiKey) == "" {
		return nil, fmt.Errorf("GEMINI_API_KEY is required for gemini embedding provider")
	}
	if strings.TrimSpace(baseURL) == "" {
		baseURL = "https://generativelanguage.googleapis.com"
	}
	if strings.TrimSpace(model) == "" {
		model = defaultGeminiModel
	}
	model = strings.TrimPrefix(model, "models/")
	if dimensions <= 0 {
		dimensions = defaultGeminiDim
	}
	if client == nil {
		client = http.DefaultClient
	}
	return &Gemini{
		apiKey:     apiKey,
		baseURL:    strings.TrimRight(baseURL, "/"),
		model:      model,
		dimensions: dimensions,
		client:     client,
	}, nil
}

func (p *Gemini) Name() string    { return "gemini" }
func (p *Gemini) Model() string   { return p.model }
func (p *Gemini) Dimensions() int { return p.dimensions }

type geminiEmbedRequest struct {
	Model                string `json:"model"`
	Content              geminiContent `json:"content"`
	TaskType             string `json:"taskType,omitempty"`
	OutputDimensionality int    `json:"outputDimensionality,omitempty"`
}

type geminiContent struct {
	Parts []geminiPart `json:"parts"`
}

type geminiPart struct {
	Text string `json:"text"`
}

type geminiEmbedResponse struct {
	Embedding *struct {
		Values []float32 `json:"values"`
	} `json:"embedding"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func (p *Gemini) Embed(ctx context.Context, text string, taskType TaskType) ([]float32, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, fmt.Errorf("cannot embed empty text")
	}

	apiTaskType := "RETRIEVAL_DOCUMENT"
	if taskType == TaskQuery {
		apiTaskType = "RETRIEVAL_QUERY"
	}

	reqBody := geminiEmbedRequest{
		Model: "models/" + p.model,
		Content: geminiContent{
			Parts: []geminiPart{{Text: text}},
		},
		TaskType:             apiTaskType,
		OutputDimensionality: p.dimensions,
	}
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}

	// The key goes in a header, never the URL: transport errors quote the URL,
	// and those errors can reach API clients.
	endpoint := fmt.Sprintf("%s/v1beta/models/%s:embedContent", p.baseURL, url.PathEscape(p.model))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", p.apiKey)

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("gemini embed request failed: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("read gemini response: %w", err)
	}

	var parsed geminiEmbedResponse
	if err := json.Unmarshal(raw, &parsed); err != nil && resp.StatusCode < 400 {
		return nil, fmt.Errorf("decode gemini response: %w", err)
	}
	if resp.StatusCode >= 400 {
		if parsed.Error != nil && parsed.Error.Message != "" {
			return nil, fmt.Errorf("gemini API error (%d): %s", resp.StatusCode, parsed.Error.Message)
		}
		return nil, fmt.Errorf("gemini API error (%d): %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if parsed.Embedding == nil {
		return nil, fmt.Errorf("gemini API returned empty embedding")
	}
	if err := ValidateVector(parsed.Embedding.Values, p.dimensions); err != nil {
		return nil, err
	}
	return parsed.Embedding.Values, nil
}
