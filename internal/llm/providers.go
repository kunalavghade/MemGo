package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/llmcpp"
)

const (
	defaultBatchSize = 32
	defaultTimeout   = 30 * time.Second
	maxResponseBytes = 8 << 20
)

type httpEmbedder struct {
	provider   string
	baseURL    string
	model      string
	dimensions int
	apiKey     string
	batchSize  int
	client     *http.Client
	call       func(ctx context.Context, h *httpEmbedder, texts []string) ([][]float32, error)
}

func newHTTPEmbedder(provider string, defaultBaseURL string, cfg Config, call func(context.Context, *httpEmbedder, []string) ([][]float32, error)) (*httpEmbedder, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("invalid %s base url %q: %w", provider, cfg.BaseURL, models.ErrInvalidInput)
	}
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		return nil, fmt.Errorf("%s embedding model is required: %w", provider, models.ErrInvalidInput)
	}
	if cfg.Dimensions < 0 {
		return nil, fmt.Errorf("%s dimensions must not be negative: %w", provider, models.ErrInvalidInput)
	}
	batchSize := cfg.BatchSize
	if batchSize <= 0 {
		batchSize = defaultBatchSize
	}
	client := cfg.Client
	if client == nil {
		timeout := cfg.Timeout
		if timeout <= 0 {
			timeout = defaultTimeout
		}
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.MaxIdleConns = 32
		transport.MaxIdleConnsPerHost = 16
		transport.IdleConnTimeout = 90 * time.Second
		client = &http.Client{Timeout: timeout, Transport: transport}
	}
	return &httpEmbedder{
		provider:   provider,
		baseURL:    baseURL,
		model:      model,
		dimensions: cfg.Dimensions,
		apiKey:     strings.TrimSpace(cfg.APIKey),
		batchSize:  batchSize,
		client:     client,
		call:       call,
	}, nil
}

func (h *httpEmbedder) ModelID() string { return h.model }
func (h *httpEmbedder) Dimensions() int { return h.dimensions }
func (h *httpEmbedder) Close() error {
	if h.client != nil {
		h.client.CloseIdleConnections()
	}
	return nil
}

func (h *httpEmbedder) EmbedBatch(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return [][]float32{}, nil
	}
	out := make([][]float32, 0, len(texts))
	for start := 0; start < len(texts); start += h.batchSize {
		end := min(start+h.batchSize, len(texts))
		chunk := texts[start:end]
		vecs, err := h.call(ctx, h, chunk)
		if err != nil {
			return nil, fmt.Errorf("%s embed batch: %w", h.provider, err)
		}
		if len(vecs) != len(chunk) {
			return nil, fmt.Errorf("%s returned %d embeddings for %d inputs", h.provider, len(vecs), len(chunk))
		}
		for i, vec := range vecs {
			if len(vec) == 0 {
				return nil, fmt.Errorf("%s returned empty embedding at index %d", h.provider, i)
			}
			if h.dimensions > 0 && len(vec) != h.dimensions {
				return nil, fmt.Errorf("%s expected %d dimensions got %d", h.provider, h.dimensions, len(vec))
			}
		}
		out = append(out, vecs...)
	}
	return out, nil
}

func (h *httpEmbedder) postJSON(ctx context.Context, path string, headers map[string]string, body any, target any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("encoding request body: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.baseURL+path, bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("creating request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		if v != "" {
			req.Header.Set(k, v)
		}
	}

	resp, err := h.client.Do(req)
	if err != nil {
		return fmt.Errorf("calling %s: %w", path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("reading response: %w", err)
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("status %d from %s: %s", resp.StatusCode, path, strings.TrimSpace(string(respBody)))
	}
	if target == nil || len(respBody) == 0 {
		return nil
	}
	if err := json.Unmarshal(respBody, target); err != nil {
		return fmt.Errorf("decoding response from %s: %w", path, err)
	}
	return nil
}

func openOllama(cfg Config) (Embedder, error) {
	return newHTTPEmbedder("ollama", "http://localhost:11434", cfg, func(ctx context.Context, h *httpEmbedder, texts []string) ([][]float32, error) {
		var resp struct {
			Embeddings [][]float32 `json:"embeddings"`
		}
		err := h.postJSON(ctx, "/api/embed", nil, map[string]any{
			"model": h.model,
			"input": texts,
		}, &resp)
		return resp.Embeddings, err
	})
}

func openGemini(cfg Config) (Embedder, error) {
	return newHTTPEmbedder("gemini", "https://generativelanguage.googleapis.com", cfg, func(ctx context.Context, h *httpEmbedder, texts []string) ([][]float32, error) {
		if h.apiKey == "" {
			return nil, fmt.Errorf("gemini api key is required: %w", models.ErrInvalidInput)
		}
		modelPath := "models/" + strings.TrimPrefix(h.model, "models/")
		reqs := make([]map[string]any, len(texts))
		for i, text := range texts {
			item := map[string]any{
				"model": modelPath,
				"content": map[string]any{
					"parts": []map[string]string{{"text": text}},
				},
			}
			if h.dimensions > 0 {
				item["outputDimensionality"] = h.dimensions
			}
			reqs[i] = item
		}
		var resp struct {
			Embeddings []struct {
				Values []float32 `json:"values"`
			} `json:"embeddings"`
		}
		path := "/v1beta/" + modelPath + ":batchEmbedContents"
		err := h.postJSON(ctx, path, map[string]string{"x-goog-api-key": h.apiKey}, map[string]any{"requests": reqs}, &resp)
		if err != nil {
			return nil, err
		}
		out := make([][]float32, len(resp.Embeddings))
		for i, item := range resp.Embeddings {
			out[i] = item.Values
		}
		return out, nil
	})
}

func openCohere(cfg Config) (Embedder, error) {
	return newHTTPEmbedder("cohere", "https://api.cohere.com", cfg, func(ctx context.Context, h *httpEmbedder, texts []string) ([][]float32, error) {
		if h.apiKey == "" {
			return nil, fmt.Errorf("cohere api key is required: %w", models.ErrInvalidInput)
		}
		var resp struct {
			Embeddings struct {
				Float [][]float32 `json:"float"`
			} `json:"embeddings"`
		}
		inputType := "search_document"
		if cfg.Purpose == PurposeQuery {
			inputType = "search_query"
		}
		headers := map[string]string{"Authorization": "Bearer " + h.apiKey}
		body := map[string]any{
			"model":           h.model,
			"texts":           texts,
			"input_type":      inputType,
			"embedding_types": []string{"float"},
		}
		err := h.postJSON(ctx, "/v2/embed", headers, body, &resp)
		return resp.Embeddings.Float, err
	})
}

func openHuggingFace(cfg Config) (Embedder, error) {
	return newHTTPEmbedder("huggingface", "https://router.huggingface.co", cfg, func(ctx context.Context, h *httpEmbedder, texts []string) ([][]float32, error) {
		var resp [][]float32
		headers := map[string]string{}
		if h.apiKey != "" {
			headers["Authorization"] = "Bearer " + h.apiKey
		}
		err := h.postJSON(ctx, "/embed", headers, map[string]any{"inputs": texts}, &resp)
		return resp, err
	})
}

func openGrok(cfg Config) (Embedder, error) {
	if strings.TrimSpace(cfg.BaseURL) == "" {
		cfg.BaseURL = "https://api.x.ai"
	}
	return openOpenAICompatible(cfg)
}

type anthropicCompleter struct {
	baseURL string
	model   string
	apiKey  string
	client  *http.Client
}

func openAnthropicCompleter(cfg Config) (Completer, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		baseURL = "https://api.anthropic.com"
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("invalid anthropic base url %q: %w", cfg.BaseURL, models.ErrInvalidInput)
	}
	model := strings.TrimSpace(cfg.ChatModel)
	if model == "" {
		model = strings.TrimSpace(cfg.Model)
	}
	if model == "" {
		return nil, fmt.Errorf("anthropic model is required: %w", models.ErrInvalidInput)
	}
	apiKey := strings.TrimSpace(cfg.APIKey)
	if apiKey == "" {
		return nil, fmt.Errorf("anthropic api key is required: %w", models.ErrInvalidInput)
	}
	client := cfg.Client
	if client == nil {
		timeout := cfg.Timeout
		if timeout <= 0 {
			timeout = defaultTimeout
		}
		client = &http.Client{Timeout: timeout}
	}
	return &anthropicCompleter{
		baseURL: baseURL,
		model:   model,
		apiKey:  apiKey,
		client:  client,
	}, nil
}

func (a *anthropicCompleter) Complete(ctx context.Context, messages []llmcpp.ChatMessage) (string, error) {
	var systemParts []string
	chatMsgs := make([]map[string]string, 0, len(messages))
	for _, msg := range messages {
		if msg.Role == "system" {
			systemParts = append(systemParts, msg.Content)
			continue
		}
		role := msg.Role
		if role != "user" && role != "assistant" {
			role = "user"
		}
		chatMsgs = append(chatMsgs, map[string]string{"role": role, "content": msg.Content})
	}
	body := map[string]any{
		"model":      a.model,
		"max_tokens": 1024,
		"messages":   chatMsgs,
	}
	if len(systemParts) > 0 {
		body["system"] = strings.Join(systemParts, "\n")
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return "", fmt.Errorf("encoding anthropic request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/v1/messages", bytes.NewReader(raw))
	if err != nil {
		return "", fmt.Errorf("creating anthropic request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", a.apiKey)
	req.Header.Set("anthropic-version", "2023-06-01")

	resp, err := a.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("calling anthropic messages: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return "", fmt.Errorf("reading anthropic response: %w", err)
	}
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("anthropic status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	var parsed struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return "", fmt.Errorf("decoding anthropic response: %w", err)
	}
	for _, block := range parsed.Content {
		if block.Type == "text" && strings.TrimSpace(block.Text) != "" {
			return block.Text, nil
		}
	}
	return "", fmt.Errorf("anthropic returned empty content")
}

func (a *anthropicCompleter) Close() error {
	if a.client != nil {
		a.client.CloseIdleConnections()
	}
	return nil
}
