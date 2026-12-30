package weaviate

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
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
	scopedClass      = "MemGo memories with filter tokens"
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

	mayHoldOlderVectors bool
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
		SupportsNativeFilter: true,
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

type classSchema struct {
	Description string `json:"description"`
	Properties  []struct {
		Name string `json:"name"`
	} `json:"properties"`
}

func (c classSchema) hasProperty(name string) bool {
	for _, property := range c.Properties {
		if property.Name == name {
			return true
		}
	}
	return false
}

func tokensSchema() map[string]any {
	return map[string]any{"name": tokensProperty, "dataType": []string{"text[]"}, "tokenization": "field"}
}

func (s *Store) EnsureIndex(ctx context.Context, spec storage.IndexSpec) error {
	s.mu.RLock()
	ok := s.ensured
	s.mu.RUnlock()
	if ok {
		return nil
	}

	class, found, err := s.readClass(ctx)
	if err != nil {
		return err
	}
	if !found {
		if err := s.createClass(ctx, spec); err != nil {
			return err
		}
	} else if !class.hasProperty(tokensProperty) {
		path := "/v1/schema/" + url.PathEscape(s.class) + "/properties"
		if err := s.doJSON(ctx, http.MethodPost, path, tokensSchema(), nil); err != nil {
			return fmt.Errorf("adding %s to weaviate class %s: %w", tokensProperty, s.class, err)
		}
	}

	s.mu.Lock()
	s.ensured = true
	s.mayHoldOlderVectors = found && class.Description != scopedClass
	s.mu.Unlock()
	return nil
}

func (s *Store) readClass(ctx context.Context) (classSchema, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.baseURL+"/v1/schema/"+url.PathEscape(s.class), nil)
	if err != nil {
		return classSchema{}, false, fmt.Errorf("creating weaviate schema check: %w", err)
	}
	if s.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+s.apiKey)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return classSchema{}, false, fmt.Errorf("checking weaviate class %s: %w", s.class, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return classSchema{}, false, nil
	}
	if resp.StatusCode >= 300 {
		return classSchema{}, false, fmt.Errorf("weaviate schema check status %d", resp.StatusCode)
	}
	var class classSchema
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(&class); err != nil {
		return classSchema{}, false, fmt.Errorf("decoding weaviate class %s: %w", s.class, err)
	}
	return class, true, nil
}

func (s *Store) createClass(ctx context.Context, spec storage.IndexSpec) error {
	body := map[string]any{
		"class":       s.class,
		"description": scopedClass,
		"vectorizer":  "none",
		"vectorIndexConfig": map[string]any{
			"distance": weaviateDistance(spec.Metric),
		},
		"properties": []map[string]any{
			{"name": "memory_id", "dataType": []string{"text"}},
			{"name": "tenant_id", "dataType": []string{"text"}, "tokenization": "field"},
			{"name": "memory_type", "dataType": []string{"text"}},
			{"name": "version", "dataType": []string{"int"}},
			tokensSchema(),
		},
	}
	if err := s.doJSON(ctx, http.MethodPost, "/v1/schema", body, nil); err != nil {
		return fmt.Errorf("creating weaviate class %s: %w", s.class, err)
	}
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
			tokens, err := recordTokens(rec)
			if err != nil {
				return err
			}
			props := map[string]any{
				tokensProperty: tokens,
				"memory_id":    rec.MemoryID,
				"tenant_id":    rec.TenantID,
				"memory_type":  string(rec.MemoryType),
				"version":      rec.Version,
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

	tokens, err := scopeTokens(query.Scope)
	if err != nil {
		return nil, err
	}
	rows, err := s.query(ctx, whereClause(spec.TenantID, tokens), query.Embedding, limit)
	if err != nil {
		return nil, err
	}
	if len(tokens) > 0 && s.hasOlderVectors() {
		older, err := s.olderRows(ctx, spec.TenantID, query.Embedding, limit)
		if err != nil {
			return nil, err
		}
		rows = append(rows, older...)
		slices.SortStableFunc(rows, func(a, b row) int { return cmp.Compare(a.Additional.Distance, b.Additional.Distance) })
		rows = rows[:min(limit, len(rows))]
	}

	hits := make([]models.ScoredHit, 0, len(rows))
	for _, found := range rows {
		hits = append(hits, models.ScoredHit{
			MemoryID: found.MemoryID,
			Score:    distanceToScore(spec.Metric, found.Additional.Distance),
			Source:   "vector:" + DriverName,
		})
	}
	return hits, nil
}

type row struct {
	MemoryID   string   `json:"memory_id"`
	Tokens     []string `json:"filter_tokens"`
	Additional struct {
		Distance float64 `json:"distance"`
	} `json:"_additional"`
}

func (s *Store) hasOlderVectors() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.mayHoldOlderVectors
}

func (s *Store) olderRows(ctx context.Context, tenantID string, embedding []float32, limit int) ([]row, error) {
	rows, err := s.query(ctx, whereClause(tenantID, nil), embedding, limit)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(rows, func(r row) bool { return len(r.Tokens) > 0 }), nil
}

func (s *Store) query(ctx context.Context, where string, embedding []float32, limit int) ([]row, error) {
	var resp struct {
		Data struct {
			Get map[string][]row `json:"Get"`
		} `json:"data"`
		Errors []apiError `json:"errors"`
	}
	body := map[string]string{"query": buildGraphQLQuery(s.class, where, embedding, limit)}
	if err := s.doJSON(ctx, http.MethodPost, "/v1/graphql", body, &resp); err != nil {
		return nil, fmt.Errorf("weaviate search: %w", err)
	}
	if len(resp.Errors) > 0 {
		return nil, fmt.Errorf("weaviate search: %s", resp.Errors[0].Message)
	}
	return resp.Data.Get[s.class], nil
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

func buildGraphQLQuery(className string, where string, vector []float32, limit int) string {
	vecStr := make([]string, len(vector))
	for i, v := range vector {
		vecStr[i] = strconv.FormatFloat(float64(v), 'g', -1, 32)
	}
	return fmt.Sprintf(
		`{Get{%s(limit:%d nearVector:{vector:[%s]} where:%s){memory_id %s _additional{distance}}}}`,
		className, limit, strings.Join(vecStr, ","), where, tokensProperty,
	)
}
