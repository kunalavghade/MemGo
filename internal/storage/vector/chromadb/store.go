package chromadb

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
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
)

const (
	DriverName      = "chromadb"
	defaultTenant   = "default_tenant"
	defaultDatabase = "default_database"
	defaultBatchMax = 256
	defaultTimeout  = 10 * time.Second
	scopedMarker    = "memgo_scoped"
)

var validNamePart = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

type Config struct {
	BaseURL  string
	Tenant   string
	Database string
	APIKey   string
	Timeout  time.Duration
	Client   *http.Client
}

type Store struct {
	baseURL       string
	tenant        string
	database      string
	apiKey        string
	client        *http.Client
	mu            sync.RWMutex
	collectionIDs map[string]string
}

func New(cfg Config) (*Store, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		return nil, fmt.Errorf("chromadb base url is required: %w", models.ErrInvalidInput)
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("invalid chromadb base url %q: %w", cfg.BaseURL, models.ErrInvalidInput)
	}
	tenant := strings.TrimSpace(cfg.Tenant)
	if tenant == "" {
		tenant = defaultTenant
	}
	database := strings.TrimSpace(cfg.Database)
	if database == "" {
		database = defaultDatabase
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
		baseURL:       baseURL,
		tenant:        tenant,
		database:      database,
		apiKey:        strings.TrimSpace(cfg.APIKey),
		client:        client,
		collectionIDs: make(map[string]string),
	}, nil
}

func (s *Store) Name() string {
	return DriverName
}

func (s *Store) Capabilities() storage.Capabilities {
	return storage.Capabilities{
		SupportsHybrid:       false,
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

func (s *Store) EnsureIndex(ctx context.Context, spec storage.IndexSpec) error {
	_, err := s.ensureCollectionID(ctx, spec)
	return err
}

func (s *Store) UpsertBatch(ctx context.Context, spec storage.IndexSpec, records []storage.VectorRecord) error {
	if len(records) == 0 {
		return nil
	}
	collectionID, err := s.ensureCollectionID(ctx, spec)
	if err != nil {
		return err
	}

	endpoint := s.collectionsPath() + "/" + url.PathEscape(collectionID) + "/upsert"
	for start := 0; start < len(records); start += defaultBatchMax {
		end := min(start+defaultBatchMax, len(records))
		chunk := records[start:end]

		ids := make([]string, len(chunk))
		embeddings := make([][]float32, len(chunk))
		metadatas := make([]map[string]any, len(chunk))
		for i, rec := range chunk {
			ids[i] = rec.MemoryID
			embeddings[i] = rec.Embedding
			meta := storage.ScalarMetadata(rec.Metadata)
			for _, field := range rec.ScopeFields() {
				meta[field.Name] = field.Value
			}
			meta[scopedMarker] = true
			meta["tenant_id"] = rec.TenantID
			meta["memory_type"] = string(rec.MemoryType)
			meta["version"] = rec.Version
			metadatas[i] = meta
		}

		payload := map[string]any{
			"ids":        ids,
			"embeddings": embeddings,
			"metadatas":  metadatas,
		}
		if err := s.doJSON(ctx, http.MethodPost, endpoint, payload, nil); err != nil {
			return fmt.Errorf("chromadb upsert batch: %w", err)
		}
	}
	return nil
}

func (s *Store) DeleteBatch(ctx context.Context, spec storage.IndexSpec, memoryIDs []string) error {
	if len(memoryIDs) == 0 {
		return nil
	}
	collectionID, err := s.ensureCollectionID(ctx, spec)
	if err != nil {
		return err
	}

	endpoint := s.collectionsPath() + "/" + url.PathEscape(collectionID) + "/delete"
	for start := 0; start < len(memoryIDs); start += defaultBatchMax {
		end := min(start+defaultBatchMax, len(memoryIDs))
		payload := map[string]any{"ids": memoryIDs[start:end]}
		if err := s.doJSON(ctx, http.MethodPost, endpoint, payload, nil); err != nil {
			return fmt.Errorf("chromadb delete batch: %w", err)
		}
	}
	return nil
}

type queryResponse struct {
	IDs       [][]string  `json:"ids"`
	Distances [][]float64 `json:"distances"`
}

func (s *Store) Search(ctx context.Context, spec storage.IndexSpec, query storage.VectorQuery) ([]models.ScoredHit, error) {
	if len(query.Embedding) == 0 {
		return []models.ScoredHit{}, nil
	}
	collectionID, err := s.ensureCollectionID(ctx, spec)
	if err != nil {
		return nil, err
	}
	limit := query.Limit
	if limit <= 0 {
		limit = 10
	}

	payload := map[string]any{
		"query_embeddings": [][]float32{query.Embedding},
		"n_results":        limit,
		"include":          []string{"distances"},
	}
	if where := buildWhereFilter(spec, query.Scope); len(where) > 0 {
		payload["where"] = where
	}

	var resp queryResponse
	endpoint := s.collectionsPath() + "/" + url.PathEscape(collectionID) + "/query"
	if err := s.doJSON(ctx, http.MethodPost, endpoint, payload, &resp); err != nil {
		return nil, fmt.Errorf("chromadb search: %w", err)
	}
	if len(resp.IDs) == 0 {
		return []models.ScoredHit{}, nil
	}

	ids := resp.IDs[0]
	var distances []float64
	if len(resp.Distances) > 0 {
		distances = resp.Distances[0]
	}

	hits := make([]models.ScoredHit, len(ids))
	for i, id := range ids {
		var dist float64
		if i < len(distances) {
			dist = distances[i]
		}
		hits[i] = models.ScoredHit{
			MemoryID: id,
			Score:    distanceToScore(spec.Metric, dist),
			Source:   "vector:" + DriverName,
		}
	}
	return hits, nil
}

func (s *Store) Close() error {
	if s.client != nil {
		s.client.CloseIdleConnections()
	}
	return nil
}

type collectionResponse struct {
	ID string `json:"id"`
}

func (s *Store) ensureCollectionID(ctx context.Context, spec storage.IndexSpec) (string, error) {
	name := collectionName(spec)
	s.mu.RLock()
	id, ok := s.collectionIDs[name]
	s.mu.RUnlock()
	if ok {
		return id, nil
	}

	payload := map[string]any{
		"name":          name,
		"get_or_create": true,
		"metadata": map[string]any{
			"hnsw:space": chromaSpace(spec.Metric),
		},
	}
	var resp collectionResponse
	if err := s.doJSON(ctx, http.MethodPost, s.collectionsPath(), payload, &resp); err != nil {
		return "", fmt.Errorf("chromadb ensuring collection %s: %w", name, err)
	}
	if resp.ID == "" {
		return "", fmt.Errorf("chromadb returned empty collection id for %s", name)
	}

	s.mu.Lock()
	s.collectionIDs[name] = resp.ID
	s.mu.Unlock()
	return resp.ID, nil
}

func (s *Store) collectionsPath() string {
	return "/api/v2/tenants/" + url.PathEscape(s.tenant) + "/databases/" + url.PathEscape(s.database) + "/collections"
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

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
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
	profile := sanitizeSegment(spec.Profile, "default")
	model := sanitizeSegment(spec.ModelID, "default")
	raw := fmt.Sprintf("%s:%s:%d:%s", profile, model, spec.Dimensions, spec.Metric)
	if spec.Isolation == storage.IsolationCollectionPerTenant && spec.TenantID != "" {
		raw = spec.TenantID + ":" + raw
	}
	sum := sha256.Sum256([]byte(raw))
	return "memgo_" + hex.EncodeToString(sum[:8])
}

func sanitizeSegment(value string, fallback string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return fallback
	}
	return validNamePart.ReplaceAllString(trimmed, "_")
}

func chromaSpace(metric storage.DistanceMetric) string {
	switch metric {
	case storage.MetricDot:
		return "ip"
	case storage.MetricL2:
		return "l2"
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

func scopeClause(field storage.Field) map[string]any {
	clause := map[string]any{field.Name: field.Value}
	if !field.MissingInOlderVector {
		return clause
	}
	olderVector := map[string]any{scopedMarker: map[string]any{"$ne": true}}
	return map[string]any{"$or": []map[string]any{clause, olderVector}}
}

func buildWhereFilter(spec storage.IndexSpec, scope models.SearchScope) map[string]any {
	clauses := make([]map[string]any, 0, len(scope.Metadata)+1)
	if spec.Isolation != storage.IsolationCollectionPerTenant && spec.TenantID != "" {
		clauses = append(clauses, map[string]any{"tenant_id": spec.TenantID})
	}
	for _, field := range storage.ScopeFilters(scope) {
		clauses = append(clauses, scopeClause(field))
	}
	for k, v := range scope.Metadata {
		clauses = append(clauses, map[string]any{k: v})
	}
	if len(clauses) == 0 {
		return nil
	}
	if len(clauses) == 1 {
		return clauses[0]
	}
	return map[string]any{"$and": clauses}
}
