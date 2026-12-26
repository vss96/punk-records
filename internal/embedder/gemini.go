package embedder

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

const (
	defaultGeminiModel = "gemini-embedding-001"
	defaultGeminiDim   = 768
)

// gemini embeds text using Google Gemini's embedContent REST API.
type gemini struct {
	apiKey     string
	baseURL    string
	mdl        string
	dims       int
	httpClient *http.Client
}

// NewGemini constructs a Gemini embedder.
func NewGemini(apiKey, baseURL, model string, dimensions int, client *http.Client) (Embedder, error) {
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
	return wrapProvider(&gemini{
		apiKey:     apiKey,
		baseURL:    strings.TrimRight(baseURL, "/"),
		mdl:        model,
		dims:       dimensions,
		httpClient: client,
	}), nil
}

func (p *gemini) name() string     { return "gemini" }
func (p *gemini) model() string    { return p.mdl }
func (p *gemini) dimensions() int  { return p.dims }
func (p *gemini) concurrency() int { return hostedConcurrency }

type geminiEmbedRequest struct {
	Model                string        `json:"model"`
	Content              geminiContent `json:"content"`
	TaskType             string        `json:"taskType,omitempty"`
	OutputDimensionality int           `json:"outputDimensionality,omitempty"`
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

func (p *gemini) embed(ctx context.Context, text string, taskType TaskType) ([]float32, error) {
	apiTaskType := "RETRIEVAL_DOCUMENT"
	if taskType == TaskQuery {
		apiTaskType = "RETRIEVAL_QUERY"
	}

	reqBody := geminiEmbedRequest{
		Model: "models/" + p.mdl,
		Content: geminiContent{
			Parts: []geminiPart{{Text: text}},
		},
		TaskType:             apiTaskType,
		OutputDimensionality: p.dims,
	}

	// The key goes in a header, never the URL: transport errors quote the URL,
	// and those errors can reach API clients.
	endpoint := fmt.Sprintf("%s/v1beta/models/%s:embedContent", p.baseURL, url.PathEscape(p.mdl))
	status, raw, err := postJSON(ctx, p.httpClient, "gemini", endpoint,
		map[string]string{"x-goog-api-key": p.apiKey}, reqBody)
	if err != nil {
		return nil, err
	}

	var parsed geminiEmbedResponse
	if err := json.Unmarshal(raw, &parsed); err != nil && status < 400 {
		return nil, fmt.Errorf("decode gemini response: %w", err)
	}
	if status >= 400 {
		if parsed.Error != nil && parsed.Error.Message != "" {
			return nil, fmt.Errorf("gemini API error (%d): %s", status, parsed.Error.Message)
		}
		return nil, fmt.Errorf("gemini API error (%d): %s", status, strings.TrimSpace(string(raw)))
	}
	if parsed.Embedding == nil {
		return nil, fmt.Errorf("gemini API returned empty embedding")
	}
	return parsed.Embedding.Values, nil
}
