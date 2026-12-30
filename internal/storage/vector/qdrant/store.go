package qdrant

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
)

const (
	DriverName       = "qdrant"
	defaultBatchMax  = 512
	defaultTimeout   = 10 * time.Second
	maxResponseBytes = 4 << 20
	ownPayloadFields = 6
)

type Config struct {
	BaseURL      string
	APIKey       string
	Quantization string
	Timeout      time.Duration
	Client       *http.Client
}

type Store struct {
	baseURL      string
	apiKey       string
	quantization string
	client       *http.Client
	mu           sync.RWMutex
	ensured      map[string]struct{}
}

func New(cfg Config) (*Store, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		return nil, fmt.Errorf("qdrant base url is required: %w", models.ErrInvalidInput)
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("invalid qdrant base url %q: %w", cfg.BaseURL, models.ErrInvalidInput)
	}
	quant := strings.ToLower(strings.TrimSpace(cfg.Quantization))
	if quant != "" && quant != "int8" {
		return nil, fmt.Errorf("unsupported qdrant quantization %q: %w", cfg.Quantization, models.ErrInvalidInput)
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
		baseURL:      baseURL,
		apiKey:       strings.TrimSpace(cfg.APIKey),
		quantization: quant,
		client:       client,
		ensured:      make(map[string]struct{}),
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

func (s *Store) EnsureIndex(ctx context.Context, spec storage.IndexSpec) error {
	if spec.Dimensions <= 0 {
		return fmt.Errorf("qdrant dimensions must be positive: %w", models.ErrInvalidInput)
	}
	name := collectionName(spec)
	s.mu.RLock()
	_, ok := s.ensured[name]
	s.mu.RUnlock()
	if ok {
		return nil
	}

	path := "/collections/" + url.PathEscape(name)
	exists, err := s.collectionExists(ctx, path)
	if err != nil {
		return err
	}
	if !exists {
		body := map[string]any{
			"vectors": map[string]any{
				"size":     spec.Dimensions,
				"distance": qdrantDistance(spec.Metric),
			},
		}
		if s.quantization == "int8" {
			body["quantization_config"] = map[string]any{
				"scalar": map[string]any{
					"type":       "int8",
					"always_ram": true,
				},
			}
		}
		if err := s.doJSON(ctx, http.MethodPut, path, body, nil); err != nil {
			return fmt.Errorf("qdrant creating collection %s: %w", name, err)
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

	path := "/collections/" + url.PathEscape(collectionName(spec)) + "/points?wait=true"
	for start := 0; start < len(records); start += defaultBatchMax {
		end := min(start+defaultBatchMax, len(records))
		chunk := records[start:end]

		points := make([]map[string]any, len(chunk))
		for i, rec := range chunk {
			payload := make(map[string]any, len(rec.Metadata)+ownPayloadFields)
			for k, v := range rec.Metadata {
				payload[k] = v
			}
			for _, field := range rec.ScopeFields() {
				payload[field.Name] = field.Value
			}
			payload["tenant_id"] = rec.TenantID
			payload["memory_type"] = string(rec.MemoryType)
			payload["version"] = rec.Version
			points[i] = map[string]any{
				"id":      rec.MemoryID,
				"vector":  rec.Embedding,
				"payload": payload,
			}
		}
		if err := s.doJSON(ctx, http.MethodPut, path, map[string]any{"points": points}, nil); err != nil {
			return fmt.Errorf("qdrant upsert batch: %w", err)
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
	path := "/collections/" + url.PathEscape(collectionName(spec)) + "/points/delete?wait=true"
	for start := 0; start < len(memoryIDs); start += defaultBatchMax {
		end := min(start+defaultBatchMax, len(memoryIDs))
		body := map[string]any{"points": memoryIDs[start:end]}
		if err := s.doJSON(ctx, http.MethodPost, path, body, nil); err != nil {
			return fmt.Errorf("qdrant delete batch: %w", err)
		}
	}
	return nil
}

type queryResponse struct {
	Result struct {
		Points []struct {
			ID    any     `json:"id"`
			Score float64 `json:"score"`
		} `json:"points"`
	} `json:"result"`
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
		"query": query.Embedding,
		"limit": limit,
	}
	if query.EfSearch > 0 {
		body["params"] = map[string]any{"hnsw_ef": query.EfSearch}
	}
	if filter := buildFilter(spec, query.Scope); filter != nil {
		body["filter"] = filter
	}

	path := "/collections/" + url.PathEscape(collectionName(spec)) + "/points/query"
	var resp queryResponse
	if err := s.doJSON(ctx, http.MethodPost, path, body, &resp); err != nil {
		return nil, fmt.Errorf("qdrant search: %w", err)
	}

	hits := make([]models.ScoredHit, 0, len(resp.Result.Points))
	for _, pt := range resp.Result.Points {
		id := fmt.Sprint(pt.ID)
		hits = append(hits, models.ScoredHit{
			MemoryID: id,
			Score:    pointScore(spec.Metric, pt.Score),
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

func (s *Store) collectionExists(ctx context.Context, path string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.baseURL+path, nil)
	if err != nil {
		return false, fmt.Errorf("creating request: %w", err)
	}
	if s.apiKey != "" {
		req.Header.Set("api-key", s.apiKey)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return false, fmt.Errorf("checking qdrant collection: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes))

	if resp.StatusCode == http.StatusNotFound {
		return false, nil
	}
	if resp.StatusCode >= 300 {
		return false, fmt.Errorf("qdrant collection check status %d", resp.StatusCode)
	}
	return true, nil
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
		req.Header.Set("api-key", s.apiKey)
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

func collectionName(spec storage.IndexSpec) string {
	raw := fmt.Sprintf("%s:%s:%d:%s", spec.Profile, spec.ModelID, spec.Dimensions, spec.Metric)
	if spec.Isolation == storage.IsolationCollectionPerTenant && spec.TenantID != "" {
		raw = spec.TenantID + ":" + raw
	}
	sum := sha256.Sum256([]byte(raw))
	return "memgo_" + hex.EncodeToString(sum[:8])
}

func qdrantDistance(metric storage.DistanceMetric) string {
	switch metric {
	case storage.MetricDot:
		return "Dot"
	case storage.MetricL2:
		return "Euclid"
	default:
		return "Cosine"
	}
}

func pointScore(metric storage.DistanceMetric, score float64) float64 {
	if metric == storage.MetricL2 {
		return 1.0 / (1.0 + score)
	}
	return score
}

func fieldCondition(key string, value any) map[string]any {
	if number, ok := value.(float64); ok && number != math.Trunc(number) {
		return map[string]any{"key": key, "range": map[string]any{"gte": number, "lte": number}}
	}
	return map[string]any{"key": key, "match": map[string]any{"value": value}}
}

func scopeCondition(field storage.Field) map[string]any {
	condition := fieldCondition(field.Name, field.Value)
	if !field.MissingInOlderVector {
		return condition
	}
	missing := map[string]any{"is_empty": map[string]any{"key": field.Name}}
	return map[string]any{"should": []map[string]any{condition, missing}}
}

func buildFilter(spec storage.IndexSpec, scope models.SearchScope) map[string]any {
	must := make([]map[string]any, 0, len(scope.Metadata)+ownPayloadFields)
	if spec.Isolation != storage.IsolationCollectionPerTenant && spec.TenantID != "" {
		must = append(must, fieldCondition("tenant_id", spec.TenantID))
	}
	for _, field := range storage.ScopeFilters(scope) {
		must = append(must, scopeCondition(field))
	}
	for k, v := range scope.Metadata {
		must = append(must, fieldCondition(k, v))
	}
	if len(must) == 0 {
		return nil
	}
	return map[string]any{"must": must}
}
