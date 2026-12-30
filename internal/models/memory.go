package models

import (
	"errors"
	"maps"
	"time"
)

var (
	ErrNotFound          = errors.New("not found")
	ErrConflict          = errors.New("version conflict")
	ErrInvalidInput      = errors.New("invalid input")
	ErrUnsupportedDriver = errors.New("unsupported driver")
	ErrQueueEmpty        = errors.New("queue empty")
	ErrNonRetryable      = errors.New("non-retryable error")
	ErrTaskLost          = errors.New("task no longer held by this worker")
)

type MemoryType string

const (
	MemoryTypeProfile    MemoryType = "profile"
	MemoryTypePreference MemoryType = "preference"
	MemoryTypeSkill      MemoryType = "skill"
	MemoryTypeSemantic   MemoryType = "semantic"
	MemoryTypeEpisodic   MemoryType = "episodic"
)

type EventType string

const (
	EventMemoryCreated    EventType = "MemoryCreated"
	EventMemoryUpdated    EventType = "MemoryUpdated"
	EventMemoryDeleted    EventType = "MemoryDeleted"
	EventExtractionQueued EventType = "ExtractionQueued"
	EventIndexProjected   EventType = "IndexProjected"
)

const (
	QueueExtraction = "extraction_queue"
	QueueIndexing   = "indexing_queue"
	QueueReflection = "reflection_queue"
	QueueConflict   = "conflict_queue"
)

func Queues() []string {
	return []string{QueueIndexing, QueueExtraction, QueueReflection, QueueConflict}
}

const payloadTraceparent = "traceparent"

type TaskStatus string

const (
	TaskStatusPending   TaskStatus = "PENDING"
	TaskStatusRunning   TaskStatus = "RUNNING"
	TaskStatusCompleted TaskStatus = "COMPLETED"
	TaskStatusFailed    TaskStatus = "FAILED"
)

type ConsistencyMode string

const (
	ConsistencyEventual ConsistencyMode = "eventual"
	ConsistencySession  ConsistencyMode = "session"
	ConsistencyStrong   ConsistencyMode = "strong"
)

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

func (m Memory) Snapshot() map[string]any {
	snapshot := map[string]any{
		"memory_type": m.MemoryType,
		"content":     m.Content,
		"importance":  m.Importance,
		"confidence":  m.Confidence,
	}
	for key, value := range map[string]string{"agent_id": m.AgentID, "namespace": m.Namespace, "session_id": m.SessionID} {
		if value != "" {
			snapshot[key] = value
		}
	}
	if len(m.Metadata) > 0 {
		snapshot["metadata"] = m.Metadata
	}
	if m.ExpiresAt != nil {
		snapshot["expires_at"] = m.ExpiresAt.UTC().Format(time.RFC3339Nano)
	}
	return snapshot
}

type HistoryEvent struct {
	EventID   int64          `json:"event_id"`
	MemoryID  string         `json:"memory_id"`
	TenantID  string         `json:"tenant_id"`
	EventType EventType      `json:"event_type"`
	Version   int64          `json:"version"`
	Payload   map[string]any `json:"payload"`
	CreatedAt time.Time      `json:"created_at"`
}

type Task struct {
	ID          string         `json:"task_id"`
	QueueName   string         `json:"queue_name"`
	Status      TaskStatus     `json:"status"`
	Payload     map[string]any `json:"payload"`
	RetryCount  int            `json:"retry_count"`
	AvailableAt time.Time      `json:"available_at"`
	CreatedAt   time.Time      `json:"created_at"`
}

func (t Task) WithTrace(traceparent string) Task {
	if traceparent == "" {
		return t
	}
	payload := make(map[string]any, len(t.Payload)+1)
	maps.Copy(payload, t.Payload)
	payload[payloadTraceparent] = traceparent
	t.Payload = payload
	return t
}

func (t Task) Traceparent() string {
	traceparent, _ := t.Payload[payloadTraceparent].(string)
	return traceparent
}

func (t Task) WithDefaults(now time.Time) Task {
	if t.Status == "" {
		t.Status = TaskStatusPending
	}
	if t.CreatedAt.IsZero() {
		t.CreatedAt = now
	}
	if t.AvailableAt.IsZero() {
		t.AvailableAt = t.CreatedAt
	}
	return t
}

type QueueDepth struct {
	Queue  string
	Status TaskStatus
	Tasks  int64
}

type Edge struct {
	MemoryID        string `json:"memory_id"`
	RelatedMemoryID string `json:"related_memory_id"`
	RelationType    string `json:"relation_type"`
}

type LexicalDoc struct {
	MemoryID   string         `json:"memory_id"`
	TenantID   string         `json:"tenant_id"`
	MemoryType MemoryType     `json:"memory_type"`
	Version    int64          `json:"version"`
	Content    string         `json:"content"`
	Metadata   map[string]any `json:"metadata,omitempty"`
}

type ScoredHit struct {
	MemoryID string  `json:"memory_id"`
	Score    float64 `json:"score"`
	Source   string  `json:"source"`
}

type SearchResult struct {
	Items          []RankedMemory `json:"items"`
	DegradedStores []string       `json:"degraded_stores,omitempty"`
	LatencyMs      int64          `json:"latency_ms"`
}

type RankedMemory struct {
	Memory Memory  `json:"memory"`
	Score  float64 `json:"score"`
	Source string  `json:"source"`
}
