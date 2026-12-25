package embedder

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

const (
	defaultOllamaModel = "embeddinggemma" // ADR-0019
	defaultOllamaDim   = 768
)

// taskPrompts are the input prefixes an asymmetric retrieval model was trained
// with. An empty prefix sends that task's text unchanged.
type taskPrompts struct {
	query    string
	document string
}

// ollamaTaskPrompts maps a model's base name (no namespace, no tag) to the
// prompts its model card documents. Ollama's /api/embed sends input to the
// model as given, so these must be added here; Gemini takes the task as an
// API field instead, and OpenAI's models are symmetric. Models not listed
// (all-minilm, bge-m3, ...) need no prompt and are embedded unchanged, as are
// Hugging Face GGUF repositories (see isHuggingFaceModel).
//
// Prompted vectors are stored under the model name plus promptsLabelSuffix
// (ADR-0013), so they are never compared with vectors made without them.
// Changing any prompt here changes the vectors too: bump the suffix with it.
var ollamaTaskPrompts = map[string]taskPrompts{
	"nomic-embed-text":        {query: "search_query: ", document: "search_document: "},
	"nomic-embed-text-v2-moe": {query: "search_query: ", document: "search_document: "},
	"embeddinggemma":          {query: "task: search result | query: ", document: "title: none | text: "},
	"qwen3-embedding": {
		query: "Instruct: Given a web search query, retrieve relevant passages that answer the query\nQuery:",
	},
	"mxbai-embed-large":       {query: "Represent this sentence for searching relevant passages: "},
	"snowflake-arctic-embed":  {query: "Represent this sentence for searching relevant passages: "},
	"snowflake-arctic-embed2": {query: "query: "},
}

// promptsLabelSuffix marks the stored model name of embeddings made with
// ollamaTaskPrompts.
const promptsLabelSuffix = "+prompts-v1"

// ollamaBaseModel reduces an Ollama model reference such as
// "registry.ollama.ai/library/nomic-embed-text:v1.5" or
// "nomic-embed-text@sha256:..." to "nomic-embed-text".
func ollamaBaseModel(model string) string {
	name := strings.ToLower(strings.TrimSpace(model))
	if i := strings.IndexByte(name, '@'); i >= 0 {
		name = name[:i]
	}
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		name = name[i+1:]
	}
	if i := strings.IndexByte(name, ':'); i >= 0 {
		name = name[:i]
	}
	return name
}

// isHuggingFaceModel reports whether model names a Hugging Face repository
// (hf.co/<org>/<repo>). Those names vary too much to match reliably, so none
// gets prompts, not even one named like a listed model (ADR-0013).
func isHuggingFaceModel(model string) bool {
	ref := strings.ToLower(strings.TrimSpace(model))
	return strings.HasPrefix(ref, "hf.co/") || strings.HasPrefix(ref, "huggingface.co/")
}

// ollama embeds text using a local or remote Ollama /api/embed server.
type ollama struct {
	baseURL    string
	mdl        string // the model Ollama runs
	label      string // the model name stored with each embedding
	prompts    *taskPrompts
	dims       int
	httpClient *http.Client
}

// NewOllama constructs an Ollama embedder. With taskPrompts, text for a
// model listed in ollamaTaskPrompts gets that model's query or document
// prompt, and its embeddings are labeled model+promptsLabelSuffix.
func NewOllama(baseURL, model string, dimensions int, taskPrompts bool, client *http.Client) (Embedder, error) {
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
	p := &ollama{
		baseURL:    strings.TrimRight(baseURL, "/"),
		mdl:        model,
		label:      model,
		dims:       dimensions,
		httpClient: client,
	}
	if taskPrompts && !isHuggingFaceModel(model) {
		if tp, ok := ollamaTaskPrompts[ollamaBaseModel(model)]; ok {
			p.prompts = &tp
			p.label = model + promptsLabelSuffix
		}
	}
	return wrapProvider(p), nil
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
func (p *ollama) model() string   { return p.label }
func (p *ollama) dimensions() int { return p.dims }

// concurrency is 1 because Ollama on a CPU answers one request at a time, and
// time spent waiting for its turn would count towards a request's timeout.
func (p *ollama) concurrency() int { return 1 }

type ollamaEmbedRequest struct {
	Model string `json:"model"`
	Input string `json:"input"`
}

type ollamaEmbedResponse struct {
	Embeddings [][]float32 `json:"embeddings"`
	Error      string      `json:"error,omitempty"`
}

// input is the text sent to the model for task: text with the model's prompt, if any.
func (p *ollama) input(text string, task TaskType) string {
	if p.prompts == nil {
		return text
	}
	if task == TaskQuery {
		return p.prompts.query + text
	}
	return p.prompts.document + text
}

func (p *ollama) embed(ctx context.Context, text string, task TaskType) ([]float32, error) {
	status, raw, err := postJSON(ctx, p.httpClient, "ollama", p.baseURL+"/api/embed", nil,
		ollamaEmbedRequest{Model: p.mdl, Input: p.input(text, task)})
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
