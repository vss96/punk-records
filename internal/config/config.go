package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/embedder"
)

// MaxEmbeddingDimensions bounds configured embedding dimensions to the maximum
// supported by PostgreSQL pgvector (16000 for vector/halfvec).
const MaxEmbeddingDimensions = 16000

// ServerConfig configures the punkd HTTP + Streamable MCP daemon.
type ServerConfig struct {
	ListenAddr          string
	DatabaseURL         string
	StorageBackend      string // "postgres" or "memory"
	APIKey              string
	EmbeddingProvider   string // "localhash", "openai", "gemini", "ollama"
	EmbeddingModel      string
	EmbeddingDimensions int
	OpenAIAPIKey        string
	OpenAIBaseURL       string
	GeminiAPIKey        string
	GeminiBaseURL       string
	OllamaURL           string
	// OllamaTaskPrompts adds the model's query/document prompt to Ollama
	// input (ADR-0013). Default true; false keeps facts stored without them searchable.
	OllamaTaskPrompts bool
	// ExactSearchMaxFacts: PostgreSQL scopes with at most this many matching
	// facts are searched exactly rather than through HNSW (ADR-0011). -1 means unset.
	ExactSearchMaxFacts int
	DefaultContext      domain.CallerContext
}

// LoadServerConfig reads and validates server configuration from environment variables.
func LoadServerConfig() (ServerConfig, error) {
	return ParseServerConfig(os.Getenv)
}

// ParseServerConfig reads and validates server configuration using getenv.
func ParseServerConfig(getenv func(string) string) (ServerConfig, error) {
	apiKey := strings.TrimSpace(getenv("PUNK_API_KEY"))
	// Clients keep a named key in the same variable. Taking one for punkd's own
	// would let its holder do everything, whatever its role (ADR-0021).
	if domain.IsKeySecret(apiKey) {
		return ServerConfig{}, errors.New("PUNK_API_KEY is a secret from \"punk keys create\"; punkd's own key opens everything, so give it one that nobody else has, such as the output of \"openssl rand -hex 32\"")
	}
	// Without an API key every request is let through, so listening on the
	// network takes an explicit PUNK_ADDR.
	defaultAddr := "127.0.0.1:8080"
	if apiKey != "" {
		defaultAddr = ":8080"
	}
	listenAddr := envOrDefaultFrom(getenv, "PUNK_ADDR", defaultAddr)
	_, portStr, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return ServerConfig{}, fmt.Errorf("invalid PUNK_ADDR %q: %w", listenAddr, err)
	}
	if port, err := strconv.Atoi(portStr); err != nil || port < 0 || port > 65535 {
		return ServerConfig{}, fmt.Errorf("invalid PUNK_ADDR %q: port must be an integer between 0 and 65535", listenAddr)
	}

	dbURL := strings.TrimSpace(getenv("DATABASE_URL"))
	storage := strings.ToLower(strings.TrimSpace(getenv("PUNK_STORAGE")))
	if storage == "" {
		if dbURL != "" {
			storage = "postgres"
		} else {
			storage = "memory"
		}
	}
	switch storage {
	case "postgres":
		if dbURL == "" {
			return ServerConfig{}, fmt.Errorf("DATABASE_URL is required when PUNK_STORAGE=postgres")
		}
	case "memory":
	default:
		return ServerConfig{}, fmt.Errorf("unknown PUNK_STORAGE %q (supported: postgres, memory)", storage)
	}

	provider := strings.ToLower(envOrDefaultFrom(getenv, "EMBEDDING_PROVIDER", "localhash"))
	openAIKey := strings.TrimSpace(getenv("OPENAI_API_KEY"))
	openAIBaseURL := envOrDefaultFrom(getenv, "OPENAI_BASE_URL", "https://api.openai.com")
	geminiKey := strings.TrimSpace(getenv("GEMINI_API_KEY"))
	geminiBaseURL := envOrDefaultFrom(getenv, "GEMINI_BASE_URL", "https://generativelanguage.googleapis.com")
	ollamaURL := envOrDefaultFrom(getenv, "OLLAMA_URL", "http://localhost:11434")
	ollamaTaskPrompts := true

	switch provider {
	case "localhash":
	case "openai":
		if openAIKey == "" {
			return ServerConfig{}, fmt.Errorf("OPENAI_API_KEY is required when EMBEDDING_PROVIDER=openai")
		}
		if err := validateHTTPURL("OPENAI_BASE_URL", openAIBaseURL); err != nil {
			return ServerConfig{}, err
		}
	case "gemini":
		if geminiKey == "" {
			return ServerConfig{}, fmt.Errorf("GEMINI_API_KEY is required when EMBEDDING_PROVIDER=gemini")
		}
		if err := validateHTTPURL("GEMINI_BASE_URL", geminiBaseURL); err != nil {
			return ServerConfig{}, err
		}
	case "ollama":
		if err := validateHTTPURL("OLLAMA_URL", ollamaURL); err != nil {
			return ServerConfig{}, err
		}
		if raw := strings.TrimSpace(getenv("OLLAMA_TASK_PROMPTS")); raw != "" {
			parsed, err := strconv.ParseBool(raw)
			if err != nil {
				return ServerConfig{}, fmt.Errorf("invalid OLLAMA_TASK_PROMPTS %q: must be true or false", raw)
			}
			ollamaTaskPrompts = parsed
		}
	default:
		return ServerConfig{}, fmt.Errorf("unknown EMBEDDING_PROVIDER %q (supported: localhash, openai, gemini, ollama)", provider)
	}

	dim := 0
	if raw := strings.TrimSpace(getenv("EMBEDDING_DIMENSIONS")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 || parsed > MaxEmbeddingDimensions {
			return ServerConfig{}, fmt.Errorf("invalid EMBEDDING_DIMENSIONS %q: must be an integer between 1 and %d", raw, MaxEmbeddingDimensions)
		}
		dim = parsed
	}

	exactMax := -1
	if raw := strings.TrimSpace(getenv("PUNK_EXACT_SEARCH_MAX_FACTS")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			return ServerConfig{}, fmt.Errorf("invalid PUNK_EXACT_SEARCH_MAX_FACTS %q: must be a non-negative integer", raw)
		}
		exactMax = parsed
	}

	return ServerConfig{
		ListenAddr:          listenAddr,
		DatabaseURL:         dbURL,
		StorageBackend:      storage,
		APIKey:              apiKey,
		EmbeddingProvider:   provider,
		EmbeddingModel:      strings.TrimSpace(getenv("EMBEDDING_MODEL")),
		EmbeddingDimensions: dim,
		OpenAIAPIKey:        openAIKey,
		OpenAIBaseURL:       openAIBaseURL,
		GeminiAPIKey:        geminiKey,
		GeminiBaseURL:       geminiBaseURL,
		OllamaURL:           ollamaURL,
		OllamaTaskPrompts:   ollamaTaskPrompts,
		ExactSearchMaxFacts: exactMax,
		DefaultContext:      loadDefaultContextFrom(getenv),
	}, nil
}

// Embedder returns the settings of the embedder c selects.
func (c ServerConfig) Embedder() embedder.Config {
	return embedder.Config{
		Provider:      c.EmbeddingProvider,
		Model:         c.EmbeddingModel,
		Dimensions:    c.EmbeddingDimensions,
		OpenAIAPIKey:  c.OpenAIAPIKey,
		OpenAIBaseURL: c.OpenAIBaseURL,
		GeminiAPIKey:  c.GeminiAPIKey,
		GeminiBaseURL: c.GeminiBaseURL,
		OllamaURL:     c.OllamaURL,
		// Off only when OLLAMA_TASK_PROMPTS=false (ADR-0013).
		DisableOllamaTaskPrompts: !c.OllamaTaskPrompts,
	}
}

// OpenWithoutAuth reports whether punkd accepts unauthenticated requests from
// beyond this machine: no API key, and a ListenAddr that is not loopback. A
// hostname other than localhost is not resolved and counts as open.
func (c ServerConfig) OpenWithoutAuth() bool {
	if c.APIKey != "" {
		return false
	}
	host, _, err := net.SplitHostPort(c.ListenAddr)
	if err != nil {
		return true
	}
	return !strings.EqualFold(host, "localhost") && !net.ParseIP(host).IsLoopback()
}

// MCPClientConfig configures the standalone stdio MCP client (punk-mcp) talking to punkd.
type MCPClientConfig struct {
	ServerURL      string
	APIKey         string
	DefaultContext domain.CallerContext
}

// LoadMCPClientConfig reads and validates stdio MCP client configuration from environment variables.
func LoadMCPClientConfig() (MCPClientConfig, error) {
	return ParseMCPClientConfig(os.Getenv)
}

// ParseMCPClientConfig reads and validates stdio MCP client configuration using getenv.
func ParseMCPClientConfig(getenv func(string) string) (MCPClientConfig, error) {
	rawURL := envOrDefaultFrom(getenv, "PUNK_URL", "http://localhost:8080")
	if err := validateHTTPURL("PUNK_URL", rawURL); err != nil {
		return MCPClientConfig{}, err
	}
	return MCPClientConfig{
		ServerURL:      strings.TrimRight(rawURL, "/"),
		APIKey:         strings.TrimSpace(getenv("PUNK_API_KEY")),
		DefaultContext: loadDefaultContextFrom(getenv),
	}, nil
}

func loadDefaultContextFrom(getenv func(string) string) domain.CallerContext {
	return domain.CallerContext{
		CompanySlug:  strings.TrimSpace(getenv("PUNK_COMPANY")),
		TeamSlug:     strings.TrimSpace(getenv("PUNK_TEAM")),
		UnitSlug:     strings.TrimSpace(getenv("PUNK_UNIT")),
		FunctionSlug: strings.TrimSpace(getenv("PUNK_FUNCTION")),
		User:         strings.TrimSpace(getenv("PUNK_USER")),
		SessionID:    strings.TrimSpace(getenv("PUNK_SESSION_ID")),
		Agent:        strings.TrimSpace(getenv("PUNK_AGENT")),
	}
}

func envOrDefaultFrom(getenv func(string) string, key, fallback string) string {
	if v := strings.TrimSpace(getenv(key)); v != "" {
		return v
	}
	return fallback
}

// validateHTTPURL checks that raw is an http(s) base URL with a host and no
// query or fragment. Its errors name the variable and the reason but never
// the value: URLs can carry credentials, which url.Redacted does not catch in
// every malformed form (https:user:pass@host keeps them in Opaque), and punkd
// logs configuration errors at startup.
func validateHTTPURL(name, raw string) error {
	u, err := url.Parse(raw)
	switch {
	case err != nil:
		return fmt.Errorf("invalid %s: not a parseable URL", name)
	case u.Scheme != "http" && u.Scheme != "https":
		return fmt.Errorf("invalid %s: scheme must be http or https", name)
	case u.Hostname() == "":
		return fmt.Errorf("invalid %s: must name a host", name)
	case u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#"):
		// ForceQuery and a literal '#' catch an empty "?" or "#", which the
		// embedders would otherwise keep in front of the paths they append.
		return fmt.Errorf("invalid %s: a base URL must not have a query or fragment", name)
	}
	if portStr := u.Port(); portStr != "" {
		if port, err := strconv.Atoi(portStr); err != nil || port <= 0 || port > 65535 {
			return fmt.Errorf("invalid %s: port must be between 1 and 65535", name)
		}
	}
	return nil
}
