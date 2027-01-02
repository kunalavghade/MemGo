package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kunalavghade/MemGo/pkg/sdk"
)

const (
	defaultImportance = 0.5
	defaultConfidence = 0.9
)

var errInvalidArguments = errors.New("invalid arguments")

type MemoryClient interface {
	Create(ctx context.Context, req sdk.CreateRequest) (sdk.CreateResponse, error)
	Search(ctx context.Context, req sdk.SearchRequest) (sdk.SearchResult, error)
	Get(ctx context.Context, memoryID string) (sdk.Memory, error)
	Update(ctx context.Context, memoryID string, req sdk.UpdateRequest) (sdk.CreateResponse, error)
	Delete(ctx context.Context, memoryID string) (sdk.DeleteResponse, error)
	History(ctx context.Context, memoryID string) (sdk.HistoryResponse, error)
	Feedback(ctx context.Context, memoryID string, isHelpful bool) (sdk.FeedbackResponse, error)
}

type tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	run         func(ctx context.Context, arguments json.RawMessage) (any, error)
}

type savedMemory struct {
	ID         string    `json:"id"`
	Content    string    `json:"content"`
	MemoryType string    `json:"memory_type"`
	Score      float64   `json:"score,omitempty"`
	UpdatedAt  time.Time `json:"updated_at"`
}

func memoryTools(memories MemoryClient) []tool {
	text := func(description string) map[string]any {
		return map[string]any{"type": "string", "description": description}
	}
	memoryType := map[string]any{"type": "string", "enum": []string{"profile", "preference", "skill", "semantic", "episodic"}}
	return []tool{
		{
			Name:        "save_memory",
			Description: "Save one durable fact, preference or event so it can be recalled later.",
			InputSchema: objectSchema([]string{"content"}, map[string]any{
				"content":     text("The fact to remember, written so it makes sense on its own."),
				"memory_type": memoryType,
				"session_id":  text("Conversation this came from. Memories in one session improve each other's recall."),
				"occurred_at": text("When this was said or happened, as RFC 3339. Words like yesterday are then saved with their real date."),
			}),
			run: saveMemory(memories),
		},
		{
			Name:        "search_memory",
			Description: "Find saved memories relevant to a question.",
			InputSchema: objectSchema([]string{"query"}, map[string]any{
				"query":       text("What to look for, in plain language."),
				"limit":       map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
				"memory_type": memoryType,
				"session_id":  text("Only search this conversation."),
			}),
			run: searchMemory(memories),
		},
		{
			Name:        "update_memory",
			Description: "Replace the content of a saved memory. The earlier text stays in its history.",
			InputSchema: objectSchema([]string{"memory_id", "content"}, map[string]any{"memory_id": text("Memory to change."), "content": text("New content.")}),
			run:         updateMemory(memories),
		},
		{
			Name:        "forget_memory",
			Description: "Delete a saved memory.",
			InputSchema: objectSchema([]string{"memory_id"}, map[string]any{"memory_id": text("Memory to delete.")}),
			run:         forgetMemory(memories),
		},
		{
			Name:        "memory_history",
			Description: "Show how a memory changed over time.",
			InputSchema: objectSchema([]string{"memory_id"}, map[string]any{"memory_id": text("Memory to inspect.")}),
			run:         memoryHistory(memories),
		},
		{
			Name:        "rate_memory",
			Description: "Record whether a recalled memory was helpful, which adjusts its future ranking.",
			InputSchema: objectSchema([]string{"memory_id", "helpful"}, map[string]any{"memory_id": text("Memory to rate."), "helpful": map[string]any{"type": "boolean"}}),
			run:         rateMemory(memories),
		},
	}
}

func objectSchema(required []string, properties map[string]any) map[string]any {
	return map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}
}

func decodeArguments(raw json.RawMessage, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("%w: %w", errInvalidArguments, err)
	}
	return nil
}

func requireText(name string, value string) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("%w: %s is required", errInvalidArguments, name)
	}
	return nil
}

func saveMemory(memories MemoryClient) func(context.Context, json.RawMessage) (any, error) {
	return func(ctx context.Context, raw json.RawMessage) (any, error) {
		var args struct {
			Content    string         `json:"content"`
			MemoryType sdk.MemoryType `json:"memory_type"`
			SessionID  string         `json:"session_id"`
			OccurredAt *time.Time     `json:"occurred_at"`
		}
		if err := errors.Join(decodeArguments(raw, &args), requireText("content", args.Content)); err != nil {
			return nil, err
		}
		if args.MemoryType == "" {
			args.MemoryType = sdk.MemoryTypeSemantic
		}
		created, err := memories.Create(ctx, sdk.CreateRequest{
			Content: args.Content, MemoryType: args.MemoryType, SessionID: args.SessionID, OccurredAt: args.OccurredAt,
			Importance: defaultImportance, Confidence: defaultConfidence,
		})
		if err != nil {
			return nil, fmt.Errorf("saving memory: %w", err)
		}
		return summarize(created.Memory, 0), nil
	}
}

func searchMemory(memories MemoryClient) func(context.Context, json.RawMessage) (any, error) {
	return func(ctx context.Context, raw json.RawMessage) (any, error) {
		var args struct {
			Query      string         `json:"query"`
			Limit      int            `json:"limit"`
			MemoryType sdk.MemoryType `json:"memory_type"`
			SessionID  string         `json:"session_id"`
		}
		if err := errors.Join(decodeArguments(raw, &args), requireText("query", args.Query)); err != nil {
			return nil, err
		}
		found, err := memories.Search(ctx, sdk.SearchRequest{
			Query: args.Query, Limit: args.Limit, MemoryType: args.MemoryType, SessionID: args.SessionID,
		})
		if err != nil {
			return nil, fmt.Errorf("searching memories: %w", err)
		}
		results := make([]savedMemory, 0, len(found.Items))
		for _, item := range found.Items {
			results = append(results, summarize(item.Memory, item.Score))
		}
		return map[string]any{"memories": results, "degraded_stores": found.DegradedStores}, nil
	}
}

func updateMemory(memories MemoryClient) func(context.Context, json.RawMessage) (any, error) {
	return func(ctx context.Context, raw json.RawMessage) (any, error) {
		var args struct {
			MemoryID string `json:"memory_id"`
			Content  string `json:"content"`
		}
		if err := errors.Join(decodeArguments(raw, &args), requireText("memory_id", args.MemoryID), requireText("content", args.Content)); err != nil {
			return nil, err
		}
		current, err := memories.Get(ctx, args.MemoryID)
		if err != nil {
			return nil, fmt.Errorf("loading memory %s: %w", args.MemoryID, err)
		}
		updated, err := memories.Update(ctx, args.MemoryID, sdk.UpdateRequest{ExpectedVersion: current.Version, Content: &args.Content})
		if err != nil {
			return nil, fmt.Errorf("updating memory %s: %w", args.MemoryID, err)
		}
		return summarize(updated.Memory, 0), nil
	}
}

func decodeMemoryID(raw json.RawMessage) (string, error) {
	var args struct {
		MemoryID string `json:"memory_id"`
	}
	err := errors.Join(decodeArguments(raw, &args), requireText("memory_id", args.MemoryID))
	return args.MemoryID, err
}

func forgetMemory(memories MemoryClient) func(context.Context, json.RawMessage) (any, error) {
	return func(ctx context.Context, raw json.RawMessage) (any, error) {
		memoryID, err := decodeMemoryID(raw)
		if err != nil {
			return nil, err
		}
		if _, err := memories.Delete(ctx, memoryID); err != nil {
			return nil, fmt.Errorf("deleting memory %s: %w", memoryID, err)
		}
		return map[string]string{"forgotten": memoryID}, nil
	}
}

func memoryHistory(memories MemoryClient) func(context.Context, json.RawMessage) (any, error) {
	return func(ctx context.Context, raw json.RawMessage) (any, error) {
		memoryID, err := decodeMemoryID(raw)
		if err != nil {
			return nil, err
		}
		past, err := memories.History(ctx, memoryID)
		if err != nil {
			return nil, fmt.Errorf("loading history of memory %s: %w", memoryID, err)
		}
		return past, nil
	}
}

func rateMemory(memories MemoryClient) func(context.Context, json.RawMessage) (any, error) {
	return func(ctx context.Context, raw json.RawMessage) (any, error) {
		var args struct {
			MemoryID string `json:"memory_id"`
			Helpful  *bool  `json:"helpful"`
		}
		if err := errors.Join(decodeArguments(raw, &args), requireText("memory_id", args.MemoryID)); err != nil {
			return nil, err
		}
		if args.Helpful == nil {
			return nil, fmt.Errorf("%w: helpful is required", errInvalidArguments)
		}
		rated, err := memories.Feedback(ctx, args.MemoryID, *args.Helpful)
		if err != nil {
			return nil, fmt.Errorf("rating memory %s: %w", args.MemoryID, err)
		}
		return rated, nil
	}
}

func summarize(memory sdk.Memory, score float64) savedMemory {
	return savedMemory{
		ID: memory.ID, Content: memory.Content, MemoryType: string(memory.MemoryType), Score: score, UpdatedAt: memory.UpdatedAt,
	}
}
