package milvus

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
)

const (
	maxIDLength      = 128
	DriverName       = "milvus"
	defaultBatchMax  = 512
	defaultTimeout   = 10 * time.Second
	ownFields        = 8
	maxResponseBytes = 4 << 20
)

type Config struct {
	BaseURL string
	Token   string
	Timeout time.Duration
	Client  *http.Client
}

type Store struct {
	baseURL string
	token   string
	client  *http.Client
	mu      sync.RWMutex
	ensured map[string]struct{}
}

func New(cfg Config) (*Store, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		return nil, fmt.Errorf("milvus base url is required: %w", models.ErrInvalidInput)
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("invalid milvus base url %q: %w", cfg.BaseURL, models.ErrInvalidInput)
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
		client = &http.Client{
			Timeout:   timeout,
			Transport: transport,
		}
	}

	return &Store{
		baseURL: baseURL,
		token:   strings.TrimSpace(cfg.Token),
		client:  client,
		ensured: make(map[string]struct{}),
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
		NeedsDimensions:      true,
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

type apiStatusResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (s *Store) EnsureIndex(ctx context.Context, spec storage.IndexSpec) error {
	if spec.Dimensions <= 0 {
		return fmt.Errorf("milvus dimensions must be positive: %w", models.ErrInvalidInput)
	}
	name := collectionName(spec)
	s.mu.RLock()
	_, ok := s.ensured[name]
	s.mu.RUnlock()
	if ok {
		return nil
	}

	var hasResp struct {
		apiStatusResponse
		Data struct {
			Has bool `json:"has"`
		} `json:"data"`
	}
	if err := s.doJSON(ctx, "/v2/vectordb/collections/has", map[string]any{"collectionName": name}, &hasResp); err != nil {
		return fmt.Errorf("milvus checking collection %s: %w", name, err)
	}
	if !hasResp.Data.Has {
		createBody := map[string]any{
			"collectionName": name,
			"dimension":      spec.Dimensions,
			"metricType":     milvusMetric(spec.Metric),
			"idType":         "VarChar",
			"autoID":         false,
			"params": map[string]any{
				"max_length":       maxIDLength,
				"consistencyLevel": "Strong",
			},
		}
		if err := s.doJSON(ctx, "/v2/vectordb/collections/create", createBody, &apiStatusResponse{}); err != nil {
			return fmt.Errorf("milvus creating collection %s: %w", name, err)
		}
	}

	s.mu.Lock()
	s.ensured[name] = struct{}{}
	s.mu.Unlock()
	return nil
}

func (s *Store) UpsertBatch(ctx context.Context, spec storage.IndexSpec, records []storage.VectorRecord) error {
	if len(records) == 0 {
		return nil
	}
	if spec.Dimensions <= 0 {
		spec.Dimensions = len(records[0].Embedding)
	}
	if err := s.EnsureIndex(ctx, spec); err != nil {
		return err
	}

	name := collectionName(spec)
	for start := 0; start < len(records); start += defaultBatchMax {
		end := min(start+defaultBatchMax, len(records))
		chunk := records[start:end]

		data := make([]map[string]any, len(chunk))
		for i, rec := range chunk {
			row := make(map[string]any, len(rec.Metadata)+ownFields)
			for k, v := range rec.Metadata {
				row[k] = v
			}
			row["id"] = rec.MemoryID
			row["vector"] = rec.Embedding
			for _, field := range rec.ScopeFields() {
				row[field.Name] = field.Value
			}
			row["tenant_id"] = rec.TenantID
			row["memory_type"] = string(rec.MemoryType)
			row["version"] = rec.Version
			data[i] = row
		}
		body := map[string]any{
			"collectionName": name,
			"data":           data,
		}
		if err := s.doJSON(ctx, "/v2/vectordb/entities/upsert", body, &apiStatusResponse{}); err != nil {
			return fmt.Errorf("milvus upsert batch: %w", err)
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
	name := collectionName(spec)
	for start := 0; start < len(memoryIDs); start += defaultBatchMax {
		end := min(start+defaultBatchMax, len(memoryIDs))
		quoted := make([]string, end-start)
		for i, id := range memoryIDs[start:end] {
			quoted[i] = fmt.Sprintf("%q", id)
		}
		body := map[string]any{
			"collectionName": name,
			"filter":         "id in [" + strings.Join(quoted, ",") + "]",
		}
		if err := s.doJSON(ctx, "/v2/vectordb/entities/delete", body, &apiStatusResponse{}); err != nil {
			return fmt.Errorf("milvus delete batch: %w", err)
		}
	}
	return nil
}

func (s *Store) Search(ctx context.Context, spec storage.IndexSpec, query storage.VectorQuery) ([]models.ScoredHit, error) {
	if len(query.Embedding) == 0 {
		return []models.ScoredHit{}, nil
	}
	if spec.Dimensions <= 0 {
		spec.Dimensions = len(query.Embedding)
	}
	if err := s.EnsureIndex(ctx, spec); err != nil {
		return nil, err
	}
	limit := query.Limit
	if limit <= 0 {
		limit = 10
	}

	body := map[string]any{
		"collectionName": collectionName(spec),
		"data":           [][]float32{query.Embedding},
		"limit":          limit,
		"outputFields":   []string{"id"},
	}
	expr, err := buildFilterExpr(spec, query.Scope)
	if err != nil {
		return nil, err
	}
	if expr != "" {
		body["filter"] = expr
	}

	var resp struct {
		apiStatusResponse
		Data []struct {
			ID       any     `json:"id"`
			Distance float64 `json:"distance"`
		} `json:"data"`
	}
	if err := s.doJSON(ctx, "/v2/vectordb/entities/search", body, &resp); err != nil {
		return nil, fmt.Errorf("milvus search: %w", err)
	}

	hits := make([]models.ScoredHit, 0, len(resp.Data))
	for _, row := range resp.Data {
		hits = append(hits, models.ScoredHit{
			MemoryID: fmt.Sprint(row.ID),
			Score:    distanceToScore(spec.Metric, row.Distance),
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

func (s *Store) doJSON(ctx context.Context, path string, body any, target any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("encoding request body: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.baseURL+path, bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("creating request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if s.token != "" {
		req.Header.Set("Authorization", "Bearer "+s.token)
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("calling POST %s: %w", path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("reading response body: %w", err)
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("status %d from POST %s: %s", resp.StatusCode, path, strings.TrimSpace(string(respBody)))
	}
	if len(respBody) == 0 {
		return nil
	}

	var status apiStatusResponse
	if err := json.Unmarshal(respBody, &status); err == nil && status.Code != 0 {
		return fmt.Errorf("milvus error code %d from %s: %s", status.Code, path, status.Message)
	}
	if target == nil {
		return nil
	}
	if err := json.Unmarshal(respBody, target); err != nil {
		return fmt.Errorf("decoding response from POST %s: %w", path, err)
	}
	return nil
}

func collectionName(spec storage.IndexSpec) string {
	raw := fmt.Sprintf("%s:%s:%d:%s", spec.Profile, spec.ModelID, spec.Dimensions, spec.Metric)
	if spec.Isolation == storage.IsolationCollectionPerTenant && spec.TenantID != "" {
		raw = spec.TenantID + ":" + raw
	}
	sum := sha256.Sum256([]byte(raw))
	return "memgo_" + hex.EncodeToString(sum[:8])
}

func milvusMetric(metric storage.DistanceMetric) string {
	switch metric {
	case storage.MetricDot:
		return "IP"
	case storage.MetricL2:
		return "L2"
	default:
		return "COSINE"
	}
}

func distanceToScore(metric storage.DistanceMetric, distance float64) float64 {
	if metric == storage.MetricL2 {
		return 1.0 / (1.0 + distance)
	}
	return distance
}

func scopeClause(field storage.Field) string {
	clause := fmt.Sprintf("$meta[%q] == %q", field.Name, field.Value)
	if !field.MissingInOlderVector {
		return clause
	}
	return fmt.Sprintf("(%s || not exists $meta[%q])", clause, field.Name)
}

func buildFilterExpr(spec storage.IndexSpec, scope models.SearchScope) (string, error) {
	clauses := make([]string, 0, len(scope.Metadata)+ownFields)
	if spec.Isolation != storage.IsolationCollectionPerTenant && spec.TenantID != "" {
		clauses = append(clauses, fmt.Sprintf("tenant_id == %q", spec.TenantID))
	}
	for _, field := range storage.ScopeFilters(scope) {
		clauses = append(clauses, scopeClause(field))
	}
	for k, v := range scope.Metadata {
		switch typed := v.(type) {
		case string:
			clauses = append(clauses, fmt.Sprintf("$meta[%q] == %q", k, typed))
		case bool, int, int64, float64:
			clauses = append(clauses, fmt.Sprintf("$meta[%q] == %v", k, typed))
		default:
			return "", fmt.Errorf("milvus cannot filter %q by a %T: %w", k, v, models.ErrInvalidInput)
		}
	}
	return strings.Join(clauses, " && "), nil
}
