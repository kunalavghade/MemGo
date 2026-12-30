package pinecone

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
	"github.com/kunalavghade/MemGo/internal/storage"
)

const (
	DriverName       = "pinecone"
	defaultBatchMax  = 200
	defaultTimeout   = 10 * time.Second
	maxResponseBytes = 4 << 20
)

type Config struct {
	BaseURL string
	APIKey  string
	Timeout time.Duration
	Client  *http.Client
}

type Store struct {
	baseURL string
	apiKey  string
	client  *http.Client
}

func New(cfg Config) (*Store, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		return nil, fmt.Errorf("pinecone base url is required: %w", models.ErrInvalidInput)
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("invalid pinecone base url %q: %w", cfg.BaseURL, models.ErrInvalidInput)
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
		client:  client,
	}, nil
}

func (s *Store) Name() string {
	return DriverName
}

func (s *Store) Capabilities() storage.Capabilities {
	return storage.Capabilities{
		SupportsHybrid:       true,
		SupportsNativeFilter: true,
		SupportsBatchUpsert:  true,
		SupportsQuantization: false,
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

func (s *Store) EnsureIndex(_ context.Context, _ storage.IndexSpec) error {
	return nil
}

func (s *Store) UpsertBatch(ctx context.Context, spec storage.IndexSpec, records []storage.VectorRecord) error {
	if len(records) == 0 {
		return nil
	}
	ns := namespaceFor(spec)
	for start := 0; start < len(records); start += defaultBatchMax {
		end := min(start+defaultBatchMax, len(records))
		vectors := make([]map[string]any, 0, end-start)
		for _, rec := range records[start:end] {
			meta := storage.ScalarMetadata(rec.Metadata)
			for _, field := range rec.ScopeFields() {
				meta[field.Name] = field.Value
			}
			meta["tenant_id"] = rec.TenantID
			meta["memory_type"] = string(rec.MemoryType)
			meta["version"] = rec.Version
			vectors = append(vectors, map[string]any{
				"id":       rec.MemoryID,
				"values":   rec.Embedding,
				"metadata": meta,
			})
		}
		body := map[string]any{
			"vectors":   vectors,
			"namespace": ns,
		}
		if err := s.doJSON(ctx, http.MethodPost, "/vectors/upsert", body, nil); err != nil {
			return fmt.Errorf("pinecone upsert batch: %w", err)
		}
	}
	return nil
}

func (s *Store) DeleteBatch(ctx context.Context, spec storage.IndexSpec, memoryIDs []string) error {
	if len(memoryIDs) == 0 {
		return nil
	}
	ns := namespaceFor(spec)
	for start := 0; start < len(memoryIDs); start += defaultBatchMax {
		end := min(start+defaultBatchMax, len(memoryIDs))
		body := map[string]any{
			"ids":       memoryIDs[start:end],
			"namespace": ns,
		}
		if err := s.doJSON(ctx, http.MethodPost, "/vectors/delete", body, nil); err != nil {
			return fmt.Errorf("pinecone delete batch: %w", err)
		}
	}
	return nil
}

func (s *Store) Search(ctx context.Context, spec storage.IndexSpec, query storage.VectorQuery) ([]models.ScoredHit, error) {
	if len(query.Embedding) == 0 {
		return []models.ScoredHit{}, nil
	}
	limit := query.Limit
	if limit <= 0 {
		limit = 10
	}
	body := map[string]any{
		"vector":    query.Embedding,
		"topK":      limit,
		"namespace": namespaceFor(spec),
	}
	if filter := buildFilter(spec, query.Scope); len(filter) > 0 {
		body["filter"] = filter
	}

	var resp struct {
		Matches []struct {
			ID    string  `json:"id"`
			Score float64 `json:"score"`
		} `json:"matches"`
	}
	if err := s.doJSON(ctx, http.MethodPost, "/query", body, &resp); err != nil {
		return nil, fmt.Errorf("pinecone search: %w", err)
	}

	hits := make([]models.ScoredHit, 0, len(resp.Matches))
	for _, match := range resp.Matches {
		hits = append(hits, models.ScoredHit{
			MemoryID: match.ID,
			Score:    match.Score,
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
		req.Header.Set("Api-Key", s.apiKey)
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

func namespaceFor(spec storage.IndexSpec) string {
	if spec.Isolation == storage.IsolationCollectionPerTenant && spec.TenantID != "" {
		return spec.TenantID
	}
	return spec.Profile
}

func scopeCondition(field storage.Field) map[string]any {
	condition := map[string]any{field.Name: map[string]any{"$eq": field.Value}}
	if !field.MissingInOlderVector {
		return condition
	}
	missing := map[string]any{field.Name: map[string]any{"$exists": false}}
	return map[string]any{"$or": []map[string]any{condition, missing}}
}

func buildFilter(spec storage.IndexSpec, scope models.SearchScope) map[string]any {
	out := make(map[string]any, len(scope.Metadata)+2)
	for k, v := range scope.Metadata {
		out[k] = map[string]any{"$eq": v}
	}
	conditions := make([]map[string]any, 0)
	for _, field := range storage.ScopeFilters(scope) {
		conditions = append(conditions, scopeCondition(field))
	}
	if len(conditions) > 0 {
		out["$and"] = conditions
	}
	if spec.Isolation != storage.IsolationCollectionPerTenant && spec.TenantID != "" {
		out["tenant_id"] = map[string]any{"$eq": spec.TenantID}
	}
	return out
}
