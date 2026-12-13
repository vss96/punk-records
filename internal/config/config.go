package config

import (
	"os"
	"strconv"
	"strings"

	"github.com/vss96/punk-records/internal/domain"
)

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
	// ExactSearchMaxFacts: PostgreSQL scopes with at most this many matching
	// facts are searched exactly rather than through HNSW (ADR-0011). -1 means unset.
	ExactSearchMaxFacts int
	DefaultContext      domain.CallerContext
}

// LoadServerConfig reads server configuration from environment variables with sensible defaults.
func LoadServerConfig() ServerConfig {
	dbURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	storage := strings.ToLower(strings.TrimSpace(os.Getenv("PUNK_STORAGE")))
	if storage == "" {
		if dbURL != "" {
			storage = "postgres"
		} else {
			storage = "memory"
		}
	}

	dim := 0
	if raw := strings.TrimSpace(os.Getenv("EMBEDDING_DIMENSIONS")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			dim = parsed
		}
	}

	exactMax := -1
	if raw := strings.TrimSpace(os.Getenv("PUNK_EXACT_SEARCH_MAX_FACTS")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed >= 0 {
			exactMax = parsed
		}
	}

	return ServerConfig{
		ListenAddr:          envOrDefault("PUNK_ADDR", ":8080"),
		DatabaseURL:         dbURL,
		StorageBackend:      storage,
		APIKey:              strings.TrimSpace(os.Getenv("PUNK_API_KEY")),
		EmbeddingProvider:   strings.ToLower(envOrDefault("EMBEDDING_PROVIDER", "localhash")),
		EmbeddingModel:      strings.TrimSpace(os.Getenv("EMBEDDING_MODEL")),
		EmbeddingDimensions: dim,
		OpenAIAPIKey:        strings.TrimSpace(os.Getenv("OPENAI_API_KEY")),
		OpenAIBaseURL:       envOrDefault("OPENAI_BASE_URL", "https://api.openai.com"),
		GeminiAPIKey:        strings.TrimSpace(os.Getenv("GEMINI_API_KEY")),
		GeminiBaseURL:       envOrDefault("GEMINI_BASE_URL", "https://generativelanguage.googleapis.com"),
		OllamaURL:           envOrDefault("OLLAMA_URL", "http://localhost:11434"),
		ExactSearchMaxFacts: exactMax,
		DefaultContext:      loadDefaultContext(),
	}
}

// MCPClientConfig configures the standalone stdio MCP client (punk-mcp) talking to punkd.
type MCPClientConfig struct {
	ServerURL      string
	APIKey         string
	DefaultContext domain.CallerContext
}

// LoadMCPClientConfig reads stdio MCP client configuration from environment variables.
func LoadMCPClientConfig() MCPClientConfig {
	return MCPClientConfig{
		ServerURL:      strings.TrimRight(envOrDefault("PUNK_URL", "http://localhost:8080"), "/"),
		APIKey:         strings.TrimSpace(os.Getenv("PUNK_API_KEY")),
		DefaultContext: loadDefaultContext(),
	}
}

func loadDefaultContext() domain.CallerContext {
	return domain.CallerContext{
		CompanySlug:  strings.TrimSpace(os.Getenv("PUNK_COMPANY")),
		TeamSlug:     strings.TrimSpace(os.Getenv("PUNK_TEAM")),
		UnitSlug:     strings.TrimSpace(os.Getenv("PUNK_UNIT")),
		FunctionSlug: strings.TrimSpace(os.Getenv("PUNK_FUNCTION")),
		User:         strings.TrimSpace(os.Getenv("PUNK_USER")),
		SessionID:    strings.TrimSpace(os.Getenv("PUNK_SESSION_ID")),
		Agent:        strings.TrimSpace(os.Getenv("PUNK_AGENT")),
	}
}

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
