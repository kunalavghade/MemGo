package frontend

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/kunalavghade/MemGo/internal/models"
)

const (
	defaultRerankTimeout = 5 * time.Second
	maxRerankRespBytes   = 4 << 20
)

type Reranker interface {
	Rerank(ctx context.Context, query string, items []models.RankedMemory) ([]models.RankedMemory, error)
}

type HTTPRerankerConfig struct {
	BaseURL string
	Model   string
	APIKey  string
	Timeout time.Duration
	Client  *http.Client
}

type HTTPReranker struct {
	endpoint string
	model    string
	apiKey   string
	client   *http.Client
}

func NewHTTPReranker(cfg HTTPRerankerConfig) (*HTTPReranker, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		return nil, fmt.Errorf("reranker base url is required: %w", models.ErrInvalidInput)
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("invalid reranker base url %q: %w", cfg.BaseURL, models.ErrInvalidInput)
	}
	client := cfg.Client
	if client == nil {
		timeout := cfg.Timeout
		if timeout <= 0 {
			timeout = defaultRerankTimeout
		}
		client = &http.Client{Timeout: timeout}
	}
	return &HTTPReranker{
		endpoint: baseURL + "/v1/rerank",
		model:    strings.TrimSpace(cfg.Model),
		apiKey:   strings.TrimSpace(cfg.APIKey),
		client:   client,
	}, nil
}

type rerankResponse struct {
	Results []struct {
		Index          int     `json:"index"`
		RelevanceScore float64 `json:"relevance_score"`
	} `json:"results"`
}

func (r *HTTPReranker) Rerank(ctx context.Context, query string, items []models.RankedMemory) ([]models.RankedMemory, error) {
	if len(items) <= 1 || strings.TrimSpace(query) == "" {
		return items, nil
	}
	docs := make([]string, len(items))
	for i, item := range items {
		docs[i] = item.Memory.Content
	}
	payload := map[string]any{
		"query":     query,
		"documents": docs,
		"top_n":     len(docs),
	}
	if r.model != "" {
		payload["model"] = r.model
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("encoding rerank request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("creating rerank request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if r.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+r.apiKey)
	}

	resp, err := r.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("calling rerank endpoint: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxRerankRespBytes))
	if err != nil {
		return nil, fmt.Errorf("reading rerank response: %w", err)
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("rerank status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}

	var parsed rerankResponse
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return nil, fmt.Errorf("decoding rerank response: %w", err)
	}
	if len(parsed.Results) == 0 {
		return items, nil
	}

	reranked := make([]models.RankedMemory, 0, len(parsed.Results))
	for _, entry := range parsed.Results {
		if entry.Index < 0 || entry.Index >= len(items) {
			continue
		}
		item := items[entry.Index]
		item.Score = entry.RelevanceScore
		reranked = append(reranked, item)
	}
	slices.SortFunc(reranked, func(a, b models.RankedMemory) int {
		if a.Score > b.Score {
			return -1
		}
		if a.Score < b.Score {
			return 1
		}
		return strings.Compare(a.Memory.ID, b.Memory.ID)
	})
	return reranked, nil
}
