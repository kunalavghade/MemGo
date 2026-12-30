package llm

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/llmcpp"
)

type Embedder interface {
	ModelID() string
	Dimensions() int
	EmbedBatch(ctx context.Context, texts []string) ([][]float32, error)
	Close() error
}

type Completer interface {
	Complete(ctx context.Context, messages []llmcpp.ChatMessage) (string, error)
	Close() error
}

type Config struct {
	Provider   string
	BaseURL    string
	Model      string
	ChatModel  string
	Dimensions int
	APIKey     string
	BatchSize  int
	Timeout    time.Duration
	Purpose    Purpose
	Client     *http.Client
}

type EmbedderFactory func(cfg Config) (Embedder, error)

type Registry struct {
	mu       sync.RWMutex
	backends map[string]EmbedderFactory
}

func NewRegistry() *Registry {
	return &Registry{
		backends: make(map[string]EmbedderFactory),
	}
}

var defaultRegistry = newDefaultRegistry()

func DefaultRegistry() *Registry {
	return defaultRegistry
}

func newDefaultRegistry() *Registry {
	r := NewRegistry()
	r.Register("openai", openOpenAICompatible)
	r.Register("llamacpp", openOpenAICompatible)
	r.Register("ollama", openOllama)
	r.Register("gemini", openGemini)
	r.Register("cohere", openCohere)
	r.Register("huggingface", openHuggingFace)
	r.Register("grok", openGrok)
	return r
}

func (r *Registry) Register(name string, factory EmbedderFactory) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.backends[strings.ToLower(strings.TrimSpace(name))] = factory
}

func (r *Registry) Providers() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.backends))
	for k := range r.backends {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func (r *Registry) OpenEmbedder(cfg Config) (Embedder, error) {
	provider := strings.ToLower(strings.TrimSpace(cfg.Provider))
	if provider == "" {
		provider = "openai"
	}
	r.mu.RLock()
	factory, ok := r.backends[provider]
	r.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("embedding provider %q: %w", provider, models.ErrUnsupportedDriver)
	}
	return factory(cfg)
}

func OpenCompleter(cfg Config) (Completer, error) {
	provider := strings.ToLower(strings.TrimSpace(cfg.Provider))
	switch provider {
	case "", "openai", "llamacpp", "ollama":
		return llmcpp.New(llmcpp.Config{
			BaseURL:    cfg.BaseURL,
			Model:      cfg.Model,
			ChatModel:  cfg.ChatModel,
			Dimensions: cfg.Dimensions,
			APIKey:     cfg.APIKey,
			BatchSize:  cfg.BatchSize,
			Timeout:    cfg.Timeout,
			Client:     cfg.Client,
		})
	case "grok":
		if strings.TrimSpace(cfg.BaseURL) == "" {
			cfg.BaseURL = "https://api.x.ai"
		}
		return llmcpp.New(llmcpp.Config{
			BaseURL:    cfg.BaseURL,
			Model:      cfg.Model,
			ChatModel:  cfg.ChatModel,
			Dimensions: cfg.Dimensions,
			APIKey:     cfg.APIKey,
			BatchSize:  cfg.BatchSize,
			Timeout:    cfg.Timeout,
			Client:     cfg.Client,
		})
	case "claude", "anthropic":
		return openAnthropicCompleter(cfg)
	default:
		return nil, fmt.Errorf("chat completion not supported for provider %q", provider)
	}
}

func openOpenAICompatible(cfg Config) (Embedder, error) {
	return llmcpp.New(llmcpp.Config{
		BaseURL:    cfg.BaseURL,
		Model:      cfg.Model,
		ChatModel:  cfg.ChatModel,
		Dimensions: cfg.Dimensions,
		APIKey:     cfg.APIKey,
		BatchSize:  cfg.BatchSize,
		Timeout:    cfg.Timeout,
		Client:     cfg.Client,
	})
}
