package llmcpp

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
)

const (
	defaultBatchSize   = 32
	defaultTimeout     = 30 * time.Second
	maxResponseBytes   = 8 << 20
	defaultTemperature = 0.0
)

type Config struct {
	BaseURL    string
	Model      string
	ChatModel  string
	Dimensions int
	APIKey     string
	BatchSize  int
	Timeout    time.Duration
	Client     *http.Client
}

type Client struct {
	baseURL    string
	model      string
	chatModel  string
	dimensions int
	apiKey     string
	batchSize  int
	client     *http.Client
}

type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

func New(cfg Config) (*Client, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		return nil, fmt.Errorf("llmcpp base url is required: %w", models.ErrInvalidInput)
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("invalid llmcpp base url %q: %w", cfg.BaseURL, models.ErrInvalidInput)
	}
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		return nil, fmt.Errorf("llmcpp model is required: %w", models.ErrInvalidInput)
	}
	if cfg.Dimensions < 0 {
		return nil, fmt.Errorf("llmcpp dimensions must not be negative: %w", models.ErrInvalidInput)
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
		client = &http.Client{
			Timeout:   timeout,
			Transport: transport,
		}
	}

	chatModel := strings.TrimSpace(cfg.ChatModel)
	if chatModel == "" {
		chatModel = model
	}

	return &Client{
		baseURL:    baseURL,
		model:      model,
		chatModel:  chatModel,
		dimensions: cfg.Dimensions,
		apiKey:     strings.TrimSpace(cfg.APIKey),
		batchSize:  batchSize,
		client:     client,
	}, nil
}

func (c *Client) ModelID() string {
	return c.model
}

func (c *Client) Dimensions() int {
	return c.dimensions
}

type embeddingsResponse struct {
	Data []struct {
		Index     int       `json:"index"`
		Embedding []float32 `json:"embedding"`
	} `json:"data"`
}

func (c *Client) EmbedBatch(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return [][]float32{}, nil
	}
	results := make([][]float32, 0, len(texts))

	for start := 0; start < len(texts); start += c.batchSize {
		end := min(start+c.batchSize, len(texts))
		chunk := texts[start:end]

		payload := map[string]any{
			"model": c.model,
			"input": chunk,
		}
		var resp embeddingsResponse
		if err := c.doJSON(ctx, http.MethodPost, "/v1/embeddings", payload, &resp); err != nil {
			return nil, fmt.Errorf("llmcpp embeddings batch: %w", err)
		}
		if len(resp.Data) != len(chunk) {
			return nil, fmt.Errorf("llmcpp returned %d embeddings for %d inputs", len(resp.Data), len(chunk))
		}

		ordered := make([][]float32, len(chunk))
		for _, item := range resp.Data {
			if item.Index < 0 || item.Index >= len(chunk) {
				return nil, fmt.Errorf("llmcpp returned out-of-range embedding index %d", item.Index)
			}
			if c.dimensions > 0 && len(item.Embedding) != c.dimensions {
				return nil, fmt.Errorf("llmcpp expected %d dimensions got %d", c.dimensions, len(item.Embedding))
			}
			if len(item.Embedding) == 0 {
				return nil, fmt.Errorf("llmcpp returned empty embedding at index %d", item.Index)
			}
			ordered[item.Index] = item.Embedding
		}
		for i, vec := range ordered {
			if vec == nil {
				return nil, fmt.Errorf("llmcpp missing embedding at index %d", i)
			}
		}
		results = append(results, ordered...)
	}
	return results, nil
}

type chatResponse struct {
	Choices []struct {
		Message ChatMessage `json:"message"`
	} `json:"choices"`
}

func (c *Client) Complete(ctx context.Context, messages []ChatMessage) (string, error) {
	if len(messages) == 0 {
		return "", fmt.Errorf("at least one message is required: %w", models.ErrInvalidInput)
	}
	payload := map[string]any{
		"model":       c.chatModel,
		"messages":    messages,
		"temperature": defaultTemperature,
	}
	var resp chatResponse
	if err := c.doJSON(ctx, http.MethodPost, "/v1/chat/completions", payload, &resp); err != nil {
		return "", fmt.Errorf("llmcpp chat completion: %w", err)
	}
	if len(resp.Choices) == 0 {
		return "", fmt.Errorf("llmcpp returned no choices")
	}
	return resp.Choices[0].Message.Content, nil
}

func (c *Client) Close() error {
	if c.client != nil {
		c.client.CloseIdleConnections()
	}
	return nil
}

func (c *Client) doJSON(ctx context.Context, method string, path string, body any, target any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("encoding request body: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("creating request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("calling %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("reading response body: %w", err)
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("status %d from %s %s: %s", resp.StatusCode, method, path, strings.TrimSpace(string(respBody)))
	}
	if target == nil || len(respBody) == 0 {
		return nil
	}
	if err := json.Unmarshal(respBody, target); err != nil {
		return fmt.Errorf("decoding response from %s %s: %w", method, path, err)
	}
	return nil
}
