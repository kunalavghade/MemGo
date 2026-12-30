package weaviate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
)

const (
	DriverName       = "weaviate"
	defaultClass     = "MemGoMemory"
	defaultBatchMax  = 256
	defaultTimeout   = 10 * time.Second
	maxResponseBytes = 4 << 20
)

type Config struct {
	BaseURL string
	APIKey  string
	Class   string
	Timeout time.Duration
	Client  *http.Client
}

type Store struct {
	baseURL string
	apiKey  string
	class   string
	client  *http.Client
	mu      sync.RWMutex
	ensured bool
}

func New(cfg Config) (*Store, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		return nil, fmt.Errorf("weaviate base url is required: %w", models.ErrInvalidInput)
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("invalid weaviate base url %q: %w", cfg.BaseURL, models.ErrInvalidInput)
	}
	className := strings.TrimSpace(cfg.Class)
	if className == "" {
		className = defaultClass
	}

	client := cfg.Client
	if client == nil {
		timeout := cfg.Timeout
		if timeout <= 0 {
			timeout = defaultTimeout
		}
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.MaxIdleConns = 64
		transport.MaxIdleConnsPerHost = 32
		transport.IdleConnTimeout = 90 * time.Second
		client = &http.Client{Timeout: timeout, Transport: transport}
	}

	return &Store{
		baseURL: baseURL,
		apiKey:  strings.TrimSpace(cfg.APIKey),
		class:   className,
		client:  client,
	}, nil
}

func (s *Store) Name() string {
	return DriverName
}

func (s *Store) Capabilities() storage.Capabilities {
	return storage.Capabilities{
		SupportsHybrid:       true,
		SupportsNativeFilter: false,
		SupportsBatchUpsert:  true,
		SupportsQuantization: true,
		MaxBatchSize:         defaultBatchMax,
		IsolationModes: []storage.IsolationMode{
			storage.IsolationSharedFilter,
			storage.IsolationCollectionPerTenant,
		},
		DistanceMetrics: []storage.DistanceMetric{
			storage.MetricCosine,
			storage.MetricDot,
			storage.MetricL2,
		},
	}
}

func (s *Store) EnsureIndex(ctx context.Context, spec storage.IndexSpec) error {
	s.mu.RLock()
	ok := s.ensured
	s.mu.RUnlock()
	if ok {
		return nil
	}

	path := "/v1/schema/" + url.PathEscape(s.class)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.baseURL+path, nil)
	if err != nil {
		return fmt.Errorf("creating weaviate schema check: %w", err)
	}
	if s.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+s.apiKey)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("checking weaviate class %s: %w", s.class, err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes))

	if resp.StatusCode == http.StatusNotFound {
		body := map[string]any{
			"class":      s.class,
			"vectorizer": "none",
			"vectorIndexConfig": map[string]any{
				"distance": weaviateDistance(spec.Metric),
			},
			"properties": []map[string]any{
				{"name": "memory_id", "dataType": []string{"text"}},
				{"name": "tenant_id", "dataType": []string{"text"}, "tokenization": "field"},
				{"name": "memory_type", "dataType": []string{"text"}},
				{"name": "version", "dataType": []string{"int"}},
			},
		}
		if err := s.doJSON(ctx, http.MethodPost, "/v1/schema", body, nil); err != nil {
			return fmt.Errorf("creating weaviate class %s: %w", s.class, err)
		}
	} else if resp.StatusCode >= 300 {
		return fmt.Errorf("weaviate schema check status %d", resp.StatusCode)
	}

	s.mu.Lock()
	s.ensured = true
	s.mu.Unlock()
	return nil
}

func (s *Store) UpsertBatch(ctx context.Context, spec storage.IndexSpec, records []storage.VectorRecord) error {
	if len(records) == 0 {
		return nil
	}
	if err := s.EnsureIndex(ctx, spec); err != nil {
		return err
	}
	for start := 0; start < len(records); start += defaultBatchMax {
		end := min(start+defaultBatchMax, len(records))
		objects := make([]map[string]any, 0, end-start)
		for _, rec := range records[start:end] {
			props := map[string]any{
				"memory_id":   rec.MemoryID,
				"tenant_id":   rec.TenantID,
				"memory_type": string(rec.MemoryType),
				"version":     rec.Version,
			}
			objects = append(objects, map[string]any{
				"class":      s.class,
				"id":         rec.MemoryID,
				"vector":     rec.Embedding,
				"properties": props,
			})
		}
		var results []batchResult
		if err := s.doJSON(ctx, http.MethodPost, "/v1/batch/objects", map[string]any{"objects": objects}, &results); err != nil {
			return fmt.Errorf("weaviate upsert batch: %w", err)
		}
		if err := firstBatchError(results); err != nil {
			return err
		}
	}
	return nil
}

type apiError struct {
	Message string `json:"message"`
}

type batchResult struct {
	ID     string `json:"id"`
	Result struct {
		Errors *struct {
			Error []apiError `json:"error"`
		} `json:"errors"`
	} `json:"result"`
}

func firstBatchError(results []batchResult) error {
	for _, item := range results {
		if item.Result.Errors != nil && len(item.Result.Errors.Error) > 0 {
			return fmt.Errorf("weaviate rejected memory %s: %s", item.ID, item.Result.Errors.Error[0].Message)
		}
	}
	return nil
}

func (s *Store) DeleteBatch(ctx context.Context, spec storage.IndexSpec, memoryIDs []string) error {
	if len(memoryIDs) == 0 {
		return nil
	}
	if err := s.EnsureIndex(ctx, spec); err != nil {
		return err
	}
	for _, id := range memoryIDs {
		path := "/v1/objects/" + url.PathEscape(s.class) + "/" + url.PathEscape(id)
		req, err := http.NewRequestWithContext(ctx, http.MethodDelete, s.baseURL+path, nil)
		if err != nil {
			return fmt.Errorf("creating weaviate delete: %w", err)
		}
		if s.apiKey != "" {
			req.Header.Set("Authorization", "Bearer "+s.apiKey)
		}
		resp, err := s.client.Do(req)
		if err != nil {
			return fmt.Errorf("weaviate delete %s: %w", id, err)
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes))
		_ = resp.Body.Close()
		if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotFound {
			return fmt.Errorf("weaviate delete %s status %d", id, resp.StatusCode)
		}
	}
	return nil
}

func (s *Store) Search(ctx context.Context, spec storage.IndexSpec, query storage.VectorQuery) ([]models.ScoredHit, error) {
	if len(query.Embedding) == 0 {
		return []models.ScoredHit{}, nil
	}
	if err := s.EnsureIndex(ctx, spec); err != nil {
		return nil, err
	}
	limit := query.Limit
	if limit <= 0 {
		limit = 10
	}

	gql := buildGraphQLQuery(s.class, spec.TenantID, query.Embedding, limit)
	var resp struct {
		Data struct {
			Get map[string][]struct {
				MemoryID   string `json:"memory_id"`
				Additional struct {
					Distance float64 `json:"distance"`
				} `json:"_additional"`
			} `json:"Get"`
		} `json:"data"`
		Errors []apiError `json:"errors"`
	}
	if err := s.doJSON(ctx, http.MethodPost, "/v1/graphql", map[string]string{"query": gql}, &resp); err != nil {
		return nil, fmt.Errorf("weaviate search: %w", err)
	}

	if len(resp.Errors) > 0 {
		return nil, fmt.Errorf("weaviate search: %s", resp.Errors[0].Message)
	}

	rows := resp.Data.Get[s.class]
	hits := make([]models.ScoredHit, 0, len(rows))
	for _, row := range rows {
		hits = append(hits, models.ScoredHit{
			MemoryID: row.MemoryID,
			Score:    distanceToScore(spec.Metric, row.Additional.Distance),
			Source:   "vector:" + DriverName,
		})
	}
	return hits, nil
}

func (s *Store) Close() error {
	if s.client != nil {
		s.client.CloseIdleConnections()
	}
	return nil
}

func (s *Store) doJSON(ctx context.Context, method string, path string, body any, target any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("encoding request body: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.baseURL+path, bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("creating request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if s.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+s.apiKey)
	}

	resp, err := s.client.Do(req)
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

func weaviateDistance(metric storage.DistanceMetric) string {
	switch metric {
	case storage.MetricDot:
		return "dot"
	case storage.MetricL2:
		return "l2-squared"
	default:
		return "cosine"
	}
}

func distanceToScore(metric storage.DistanceMetric, distance float64) float64 {
	switch metric {
	case storage.MetricDot:
		return -distance
	case storage.MetricL2:
		return 1.0 / (1.0 + distance)
	default:
		return 1.0 - distance
	}
}

func buildGraphQLQuery(className string, tenantID string, vector []float32, limit int) string {
	vecStr := make([]string, len(vector))
	for i, v := range vector {
		vecStr[i] = strconv.FormatFloat(float64(v), 'g', -1, 32)
	}
	return fmt.Sprintf(
		`{Get{%s(limit:%d nearVector:{vector:[%s]} where:{path:["tenant_id"] operator:Equal valueText:%q}){memory_id _additional{distance}}}}`,
		className, limit, strings.Join(vecStr, ","), tenantID,
	)
}
