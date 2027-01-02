package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	defaultTimeout   = 15 * time.Second
	maxResponseBytes = 8 << 20
	headerTenantID   = "X-Tenant-ID"
	headerRequestID  = "X-Request-ID"
)

var (
	ErrInvalidConfig = errors.New("invalid sdk config")
	ErrNotFound      = errors.New("memory not found")
	ErrConflict      = errors.New("version conflict")
)

type MemoryType string

const (
	MemoryTypeProfile    MemoryType = "profile"
	MemoryTypePreference MemoryType = "preference"
	MemoryTypeSkill      MemoryType = "skill"
	MemoryTypeSemantic   MemoryType = "semantic"
	MemoryTypeEpisodic   MemoryType = "episodic"
)

type ConsistencyMode string

const (
	ConsistencyEventual ConsistencyMode = "eventual"
	ConsistencySession  ConsistencyMode = "session"
	ConsistencyStrong   ConsistencyMode = "strong"
)

type Options struct {
	BaseURL  string
	TenantID string
	APIKey   string
	Timeout  time.Duration
	Client   *http.Client
}

type APIError struct {
	StatusCode int
	Message    string
	RequestID  string
}

func (e *APIError) Error() string {
	if e.RequestID != "" {
		return fmt.Sprintf("memgo api status %d (request_id=%s): %s", e.StatusCode, e.RequestID, e.Message)
	}
	return fmt.Sprintf("memgo api status %d: %s", e.StatusCode, e.Message)
}

func (e *APIError) Unwrap() error {
	switch e.StatusCode {
	case http.StatusNotFound:
		return ErrNotFound
	case http.StatusConflict:
		return ErrConflict
	default:
		return nil
	}
}

type Memory struct {
	ID             string         `json:"id"`
	TenantID       string         `json:"tenant_id"`
	AgentID        string         `json:"agent_id,omitempty"`
	Namespace      string         `json:"namespace,omitempty"`
	SessionID      string         `json:"session_id,omitempty"`
	MemoryType     MemoryType     `json:"memory_type"`
	Content        string         `json:"content"`
	Importance     float64        `json:"importance"`
	Confidence     float64        `json:"confidence"`
	AccessCount    int64          `json:"access_count,omitempty"`
	LastAccessedAt *time.Time     `json:"last_accessed_at,omitempty"`
	FeedbackScore  float64        `json:"feedback_score,omitempty"`
	Metadata       map[string]any `json:"metadata,omitempty"`
	Version        int64          `json:"version"`
	LastEventID    int64          `json:"last_event_id"`
	CreatedAt      time.Time      `json:"created_at"`
	UpdatedAt      time.Time      `json:"updated_at"`
	ExpiresAt      *time.Time     `json:"expires_at,omitempty"`
}

type CreateRequest struct {
	TenantID   string         `json:"tenant_id,omitempty"`
	AgentID    string         `json:"agent_id,omitempty"`
	Namespace  string         `json:"namespace,omitempty"`
	SessionID  string         `json:"session_id,omitempty"`
	ExpiresAt  *time.Time     `json:"expires_at,omitempty"`
	OccurredAt *time.Time     `json:"occurred_at,omitempty"`
	MemoryType MemoryType     `json:"memory_type,omitempty"`
	Content    string         `json:"content"`
	Importance float64        `json:"importance,omitempty"`
	Confidence float64        `json:"confidence,omitempty"`
	Metadata   map[string]any `json:"metadata,omitempty"`
}

type CreateResponse struct {
	Memory      Memory `json:"memory"`
	EventID     int64  `json:"event_id"`
	TaskID      string `json:"task_id"`
	SyncMatched bool   `json:"sync_matched"`
}

type UpdateRequest struct {
	ExpectedVersion int64          `json:"expected_version"`
	MemoryType      MemoryType     `json:"memory_type,omitempty"`
	Content         *string        `json:"content,omitempty"`
	Importance      *float64       `json:"importance,omitempty"`
	Confidence      *float64       `json:"confidence,omitempty"`
	Metadata        map[string]any `json:"metadata,omitempty"`
	ExpiresAt       *time.Time     `json:"expires_at,omitempty"`
}

type DeleteResponse struct {
	MemoryID    string `json:"memory_id"`
	EventID     int64  `json:"event_id"`
	TaskID      string `json:"task_id"`
	SyncMatched bool   `json:"sync_matched"`
}

type ExtractRequest struct {
	TenantID   string     `json:"tenant_id,omitempty"`
	AgentID    string     `json:"agent_id,omitempty"`
	Namespace  string     `json:"namespace,omitempty"`
	SessionID  string     `json:"session_id,omitempty"`
	OccurredAt *time.Time `json:"occurred_at,omitempty"`
	Text       string     `json:"text"`
}

type ExtractResponse struct {
	TaskID      string `json:"task_id"`
	QueueName   string `json:"queue_name"`
	SyncMatched bool   `json:"sync_matched"`
}

type HistoryEvent struct {
	EventID   int64          `json:"event_id"`
	MemoryID  string         `json:"memory_id"`
	TenantID  string         `json:"tenant_id"`
	EventType string         `json:"event_type"`
	Version   int64          `json:"version"`
	Payload   map[string]any `json:"payload"`
	CreatedAt time.Time      `json:"created_at"`
}

type HistoryResponse struct {
	MemoryID string         `json:"memory_id"`
	Events   []HistoryEvent `json:"events"`
}

type Edge struct {
	MemoryID        string `json:"memory_id"`
	RelatedMemoryID string `json:"related_memory_id"`
	RelationType    string `json:"relation_type"`
}

type FeedbackResponse struct {
	MemoryID      string  `json:"memory_id"`
	FeedbackScore float64 `json:"feedback_score"`
}

type SearchRequest struct {
	TenantID    string          `json:"tenant_id,omitempty"`
	AgentID     string          `json:"agent_id,omitempty"`
	Namespace   string          `json:"namespace,omitempty"`
	SessionID   string          `json:"session_id,omitempty"`
	MemoryType  MemoryType      `json:"memory_type,omitempty"`
	Query       string          `json:"query,omitempty"`
	Embedding   []float32       `json:"embedding,omitempty"`
	Filter      map[string]any  `json:"filter,omitempty"`
	Limit       int             `json:"limit,omitempty"`
	Consistency ConsistencyMode `json:"consistency,omitempty"`
	MinEventID  int64           `json:"min_event_id,omitempty"`
}

type RankedMemory struct {
	Memory Memory  `json:"memory"`
	Score  float64 `json:"score"`
	Source string  `json:"source"`
}

type SearchResult struct {
	Items          []RankedMemory `json:"items"`
	DegradedStores []string       `json:"degraded_stores,omitempty"`
	LatencyMs      int64          `json:"latency_ms"`
}

type Client struct {
	baseURL  string
	tenantID string
	apiKey   string
	client   *http.Client
}

func NewClient(opts Options) (*Client, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if baseURL == "" {
		return nil, fmt.Errorf("base url is required: %w", ErrInvalidConfig)
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("invalid base url %q: %w", opts.BaseURL, ErrInvalidConfig)
	}

	httpClient := opts.Client
	if httpClient == nil {
		timeout := opts.Timeout
		if timeout <= 0 {
			timeout = defaultTimeout
		}
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.MaxIdleConns = 64
		transport.MaxIdleConnsPerHost = 32
		transport.IdleConnTimeout = 90 * time.Second
		httpClient = &http.Client{
			Timeout:   timeout,
			Transport: transport,
		}
	}

	return &Client{
		baseURL:  baseURL,
		tenantID: strings.TrimSpace(opts.TenantID),
		apiKey:   strings.TrimSpace(opts.APIKey),
		client:   httpClient,
	}, nil
}

func (c *Client) Create(ctx context.Context, req CreateRequest) (CreateResponse, error) {
	if req.TenantID == "" {
		req.TenantID = c.tenantID
	}
	var resp CreateResponse
	if err := c.doJSON(ctx, http.MethodPost, "/v1/memories", req.TenantID, req, &resp); err != nil {
		return CreateResponse{}, err
	}
	return resp, nil
}

func (c *Client) Get(ctx context.Context, memoryID string) (Memory, error) {
	var resp Memory
	if err := c.doJSON(ctx, http.MethodGet, "/v1/memories/"+url.PathEscape(memoryID), c.tenantID, nil, &resp); err != nil {
		return Memory{}, err
	}
	return resp, nil
}

func (c *Client) Update(ctx context.Context, memoryID string, req UpdateRequest) (CreateResponse, error) {
	var resp CreateResponse
	if err := c.doJSON(ctx, http.MethodPatch, "/v1/memories/"+url.PathEscape(memoryID), c.tenantID, req, &resp); err != nil {
		return CreateResponse{}, err
	}
	return resp, nil
}

func (c *Client) Delete(ctx context.Context, memoryID string) (DeleteResponse, error) {
	var resp DeleteResponse
	if err := c.doJSON(ctx, http.MethodDelete, "/v1/memories/"+url.PathEscape(memoryID), c.tenantID, nil, &resp); err != nil {
		return DeleteResponse{}, err
	}
	return resp, nil
}

func (c *Client) ExtractAsync(ctx context.Context, req ExtractRequest) (ExtractResponse, error) {
	if req.TenantID == "" {
		req.TenantID = c.tenantID
	}
	var resp ExtractResponse
	if err := c.doJSON(ctx, http.MethodPost, "/v1/memories/extract", req.TenantID, req, &resp); err != nil {
		return ExtractResponse{}, err
	}
	return resp, nil
}

func (c *Client) History(ctx context.Context, memoryID string) (HistoryResponse, error) {
	var resp HistoryResponse
	if err := c.doJSON(ctx, http.MethodGet, "/v1/memories/"+url.PathEscape(memoryID)+"/history", c.tenantID, nil, &resp); err != nil {
		return HistoryResponse{}, err
	}
	return resp, nil
}

func (c *Client) Link(ctx context.Context, memoryID string, relatedMemoryID string, relationType string) (Edge, error) {
	var resp Edge
	payload := map[string]string{
		"related_memory_id": relatedMemoryID,
		"relation_type":     relationType,
	}
	if err := c.doJSON(ctx, http.MethodPost, "/v1/memories/"+url.PathEscape(memoryID)+"/links", c.tenantID, payload, &resp); err != nil {
		return Edge{}, err
	}
	return resp, nil
}

func (c *Client) Feedback(ctx context.Context, memoryID string, isHelpful bool) (FeedbackResponse, error) {
	var resp FeedbackResponse
	payload := map[string]bool{"helpful": isHelpful}
	if err := c.doJSON(ctx, http.MethodPost, "/v1/memories/"+url.PathEscape(memoryID)+"/feedback", c.tenantID, payload, &resp); err != nil {
		return FeedbackResponse{}, err
	}
	return resp, nil
}

type Usage struct {
	TenantID    string `json:"tenant_id"`
	Memories    int    `json:"memories"`
	MemoryLimit int    `json:"memory_limit,omitempty"`
}

func (c *Client) Usage(ctx context.Context) (Usage, error) {
	var resp Usage
	if err := c.doJSON(ctx, http.MethodGet, "/v1/tenants/"+url.PathEscape(c.tenantID)+"/usage", c.tenantID, nil, &resp); err != nil {
		return Usage{}, err
	}
	return resp, nil
}

func (c *Client) Search(ctx context.Context, req SearchRequest) (SearchResult, error) {
	if req.TenantID == "" {
		req.TenantID = c.tenantID
	}
	var resp SearchResult
	if err := c.doJSON(ctx, http.MethodPost, "/v1/memories/search", req.TenantID, req, &resp); err != nil {
		return SearchResult{}, err
	}
	return resp, nil
}

func (c *Client) Close() error {
	if c.client != nil {
		c.client.CloseIdleConnections()
	}
	return nil
}

func (c *Client) doJSON(ctx context.Context, method string, path string, tenantID string, body any, target any) error {
	var bodyReader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encoding request body: %w", err)
		}
		bodyReader = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return fmt.Errorf("creating request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if tenantID != "" {
		req.Header.Set(headerTenantID, tenantID)
	}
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
		message := strings.TrimSpace(string(respBody))
		var errPayload struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(respBody, &errPayload) == nil && errPayload.Error != "" {
			message = errPayload.Error
		}
		return &APIError{
			StatusCode: resp.StatusCode,
			Message:    message,
			RequestID:  resp.Header.Get(headerRequestID),
		}
	}
	if target == nil || len(respBody) == 0 {
		return nil
	}
	if err := json.Unmarshal(respBody, target); err != nil {
		return fmt.Errorf("decoding response from %s %s: %w", method, path, err)
	}
	return nil
}
