package frontend_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage/memory"
)

func TestOccurredAtSavesRealDates(t *testing.T) {
	call := newLimitsServer(t, memory.NewStore(), nil)
	body := `{"memory_type":"episodic","content":"I moved yesterday","occurred_at":"2023-05-08T01:00:00+05:30","metadata":{"source":"chat"}}`
	rec := call(http.MethodPost, "/v1/memories", body)
	var created struct {
		Memory models.Memory `json:"memory"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || rec.Code != http.StatusCreated {
		t.Fatalf("got status %d err=%v body=%s", rec.Code, err, rec.Body.String())
	}
	if created.Memory.Content != "I moved yesterday (7 May 2023)" {
		t.Errorf("got content %q", created.Memory.Content)
	}
	if created.Memory.Metadata["occurred_at"] != "2023-05-08T01:00:00+05:30" || created.Memory.Metadata["source"] != "chat" {
		t.Errorf("got metadata %v", created.Memory.Metadata)
	}
}

func TestContentIsUntouchedWithoutOccurredAt(t *testing.T) {
	call := newLimitsServer(t, memory.NewStore(), nil)
	rec := call(http.MethodPost, "/v1/memories", `{"memory_type":"episodic","content":"I moved yesterday"}`)
	if !strings.Contains(rec.Body.String(), `"content":"I moved yesterday"`) {
		t.Fatalf("got body %s", rec.Body.String())
	}
}

func TestExtractionSeesTheConversationDate(t *testing.T) {
	store := memory.NewStore()
	call := newLimitsServer(t, store, nil)
	rec := call(http.MethodPost, "/v1/memories/extract", `{"text":"I moved last month","occurred_at":"2023-05-08T00:00:00Z"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("got status %d body=%s", rec.Code, rec.Body.String())
	}
	task, err := store.ClaimNext(context.Background(), models.QueueExtraction, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if want := "Conversation date: 8 May 2023\n\nI moved last month (April 2023)"; task.Payload["text"] != want {
		t.Fatalf("got text %q want %q", task.Payload["text"], want)
	}
}
