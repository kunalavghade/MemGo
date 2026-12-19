package neo4j

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
)

const (
	DriverName       = "neo4j"
	defaultDatabase  = "neo4j"
	defaultTimeout   = 10 * time.Second
	maxResponseBytes = 4 << 20
)

var validRelType = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)

type Config struct {
	BaseURL  string
	Database string
	Username string
	Password string
	Timeout  time.Duration
	Client   *http.Client
}

type Store struct {
	baseURL    string
	database   string
	authHeader string
	client     *http.Client
}

func New(cfg Config) (*Store, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		return nil, fmt.Errorf("neo4j base url is required: %w", models.ErrInvalidInput)
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("invalid neo4j base url %q: %w", cfg.BaseURL, models.ErrInvalidInput)
	}

	database := strings.TrimSpace(cfg.Database)
	if database == "" {
		database = defaultDatabase
	}

	var authHeader string
	if cfg.Username != "" || cfg.Password != "" {
		creds := base64.StdEncoding.EncodeToString([]byte(cfg.Username + ":" + cfg.Password))
		authHeader = "Basic " + creds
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
		baseURL:    baseURL,
		database:   database,
		authHeader: authHeader,
		client:     client,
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
		MaxBatchSize:         500,
		IsolationModes:       []storage.IsolationMode{storage.IsolationSharedFilter},
	}
}

func (s *Store) UpsertEdges(ctx context.Context, tenantID string, edges []models.Edge) error {
	if len(edges) == 0 {
		return nil
	}
	for _, edge := range edges {
		if !validRelType.MatchString(edge.RelationType) {
			return fmt.Errorf("invalid neo4j relation type %q: %w", edge.RelationType, models.ErrInvalidInput)
		}
		statement := fmt.Sprintf(
			"MERGE (a:Memory {tenant_id: $tenant_id, id: $memory_id}) MERGE (b:Memory {tenant_id: $tenant_id, id: $related_id}) MERGE (a)-[:%s]->(b)",
			edge.RelationType,
		)
		params := map[string]any{
			"tenant_id":  tenantID,
			"memory_id":  edge.MemoryID,
			"related_id": edge.RelatedMemoryID,
		}
		if err := s.runQuery(ctx, statement, params, nil); err != nil {
			return fmt.Errorf("neo4j upsert edge %s->%s: %w", edge.MemoryID, edge.RelatedMemoryID, err)
		}
	}
	return nil
}

func (s *Store) DeleteMemory(ctx context.Context, tenantID string, memoryID string) error {
	statement := "MATCH (m:Memory {tenant_id: $tenant_id, id: $memory_id}) DETACH DELETE m"
	params := map[string]any{
		"tenant_id": tenantID,
		"memory_id": memoryID,
	}
	if err := s.runQuery(ctx, statement, params, nil); err != nil {
		return fmt.Errorf("neo4j delete memory %s: %w", memoryID, err)
	}
	return nil
}

type queryAPIResponse struct {
	Data struct {
		Values [][]any `json:"values"`
	} `json:"data"`
	Errors []struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"errors"`
}

func (s *Store) Traverse(ctx context.Context, tenantID string, startIDs []string, maxDepth int, limit int) ([]models.ScoredHit, error) {
	if len(startIDs) == 0 {
		return []models.ScoredHit{}, nil
	}
	if maxDepth <= 0 {
		maxDepth = 2
	}
	if maxDepth > 5 {
		maxDepth = 5
	}
	if limit <= 0 {
		limit = 20
	}

	statement := fmt.Sprintf(
		"MATCH p = (start:Memory {tenant_id: $tenant_id})-[*1..%d]->(target:Memory {tenant_id: $tenant_id}) "+
			"WHERE start.id IN $start_ids AND NOT target.id IN $start_ids "+
			"RETURN target.id AS id, MAX(1.0 / length(p)) AS score ORDER BY score DESC LIMIT $limit",
		maxDepth,
	)
	params := map[string]any{
		"tenant_id": tenantID,
		"start_ids": startIDs,
		"limit":     limit,
	}

	var resp queryAPIResponse
	if err := s.runQuery(ctx, statement, params, &resp); err != nil {
		return nil, fmt.Errorf("neo4j traverse: %w", err)
	}

	hits := make([]models.ScoredHit, 0, len(resp.Data.Values))
	for _, row := range resp.Data.Values {
		if len(row) < 2 {
			continue
		}
		score, _ := row[1].(float64)
		hits = append(hits, models.ScoredHit{
			MemoryID: fmt.Sprint(row[0]),
			Score:    score,
			Source:   "graph:" + DriverName,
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

func (s *Store) runQuery(ctx context.Context, statement string, parameters map[string]any, target *queryAPIResponse) error {
	payload := map[string]any{
		"statement":  statement,
		"parameters": parameters,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encoding neo4j query: %w", err)
	}
	endpoint := "/db/" + url.PathEscape(s.database) + "/query/v2"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.baseURL+endpoint, bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("creating neo4j request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if s.authHeader != "" {
		req.Header.Set("Authorization", s.authHeader)
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("calling neo4j %s: %w", endpoint, err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("reading neo4j response: %w", err)
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("status %d from neo4j %s: %s", resp.StatusCode, endpoint, strings.TrimSpace(string(respBody)))
	}
	if len(respBody) == 0 {
		return nil
	}

	var parsed queryAPIResponse
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return fmt.Errorf("decoding neo4j response: %w", err)
	}
	if len(parsed.Errors) > 0 {
		return fmt.Errorf("neo4j error %s: %s", parsed.Errors[0].Code, parsed.Errors[0].Message)
	}
	if target != nil {
		*target = parsed
	}
	return nil
}
