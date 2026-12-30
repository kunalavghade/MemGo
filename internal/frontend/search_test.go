package frontend_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kunalavghade/MemGo/internal/frontend"
	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
	"github.com/kunalavghade/MemGo/internal/storage/memory"
)

type slowEmbedder struct {
	delay     time.Duration
	completed chan error
}

func (e slowEmbedder) EmbedBatch(ctx context.Context, _ []string) ([][]float32, error) {
	select {
	case <-time.After(e.delay):
		e.completed <- nil
		return [][]float32{{1, 0}}, nil
	case <-ctx.Done():
		e.completed <- ctx.Err()
		return nil, ctx.Err()
	}
}

func post(t *testing.T, srv *frontend.Server, path string, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("X-Tenant-ID", "t-1")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func search(t *testing.T, srv *frontend.Server, body string) models.SearchResult {
	t.Helper()
	rec := post(t, srv, "/v1/memories/search", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("search status %d body=%s", rec.Code, rec.Body.String())
	}
	var result models.SearchResult
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func addMemory(t *testing.T, store *memory.Store, m models.Memory) {
	t.Helper()
	m.TenantID = "t-1"
	if _, err := store.Create(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertLexicalBatch(context.Background(), "t-1", []models.LexicalDoc{{MemoryID: m.ID, TenantID: "t-1", Content: m.Content}}); err != nil {
		t.Fatal(err)
	}
}

func resultIDs(result models.SearchResult) string {
	ids := make([]string, len(result.Items))
	for i, item := range result.Items {
		ids[i] = item.Memory.ID
	}
	return strings.Join(ids, ",")
}

func TestSearchLetsSlowEmbeddingFinishInBackground(t *testing.T) {
	store := memory.NewStore()
	addMemory(t, store, models.Memory{ID: "m-1", Content: "likes tea"})
	embedder := slowEmbedder{delay: 80 * time.Millisecond, completed: make(chan error, 1)}
	srv := frontend.NewServer(frontend.Dependencies{
		Metadata: store, Vector: store, Lexical: lexicalAdapter{store: store},
		Embedder: embedder, EmbedTimeout: 10 * time.Millisecond, RequestTimeout: 50 * time.Millisecond,
	})
	defer srv.Close()

	result := search(t, srv, `{"query":"tea"}`)
	if resultIDs(result) != "m-1" || len(result.DegradedStores) != 1 || result.DegradedStores[0] != "embedder" {
		t.Fatalf("unexpected result %+v", result)
	}
	if err := <-embedder.completed; err != nil {
		t.Fatalf("giving up on a search must not cancel model loading, got %v", err)
	}
}

func TestSearchHonorsScopeAndExpiry(t *testing.T) {
	store := memory.NewStore()
	past := time.Now().Add(-time.Minute)
	addMemory(t, store, models.Memory{ID: "wanted", Content: "tea", MemoryType: models.MemoryTypePreference, SessionID: "s-1", AgentID: "a-1"})
	addMemory(t, store, models.Memory{ID: "other-type", Content: "tea", MemoryType: models.MemoryTypeSkill, SessionID: "s-1", AgentID: "a-1"})
	addMemory(t, store, models.Memory{ID: "other-session", Content: "tea", MemoryType: models.MemoryTypePreference, SessionID: "s-2", AgentID: "a-1"})
	addMemory(t, store, models.Memory{ID: "other-agent", Content: "tea", MemoryType: models.MemoryTypePreference, SessionID: "s-1", AgentID: "a-2"})
	addMemory(t, store, models.Memory{ID: "expired", Content: "tea", MemoryType: models.MemoryTypePreference, SessionID: "s-1", AgentID: "a-1", ExpiresAt: &past})
	if err := store.UpsertEdges(context.Background(), "t-1", []models.Edge{{MemoryID: "wanted", RelatedMemoryID: "other-type", RelationType: "r"}}); err != nil {
		t.Fatal(err)
	}
	srv := frontend.NewServer(frontend.Dependencies{Metadata: store, Lexical: lexicalAdapter{store: store}, Graph: store})
	defer srv.Close()

	got := resultIDs(search(t, srv, `{"query":"tea","memory_type":"preference","session_id":"s-1","agent_id":"a-1"}`))
	if got != "wanted" {
		t.Fatalf("got %q want only wanted", got)
	}
}

func TestSearchReturnsReplyNextToMatchedQuestion(t *testing.T) {
	store := memory.NewStore()
	start := time.Now().Add(-time.Hour)
	for i, content := range []string{"What pet did you adopt?", "A beagle called Max", "Nice weather"} {
		addMemory(t, store, models.Memory{ID: []string{"question", "reply", "later"}[i], Content: content, SessionID: "s", CreatedAt: start.Add(time.Duration(i) * time.Second)})
	}
	srv := frontend.NewServer(frontend.Dependencies{Metadata: store, Lexical: lexicalAdapter{store: store}})
	defer srv.Close()

	if got := resultIDs(search(t, srv, `{"query":"pet adopt"}`)); got != "question,reply" {
		t.Fatalf("got %q want question,reply", got)
	}
}

func TestFeedbackMovesScoreAndRejectsBadInput(t *testing.T) {
	store := memory.NewStore()
	addMemory(t, store, models.Memory{ID: "m-1", Content: "tea"})
	srv := frontend.NewServer(frontend.Dependencies{Metadata: store})
	defer srv.Close()

	if rec := post(t, srv, "/v1/memories/m-1/feedback", `{"helpful":true}`); rec.Code != http.StatusOK {
		t.Fatalf("status %d body=%s", rec.Code, rec.Body.String())
	}
	if got, _ := store.GetByID(context.Background(), "t-1", "m-1"); got.FeedbackScore <= 0 {
		t.Fatalf("got feedback score %v want positive", got.FeedbackScore)
	}
	if rec := post(t, srv, "/v1/memories/m-1/feedback", `{}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing helpful got status %d", rec.Code)
	}
	if rec := post(t, srv, "/v1/memories/none/feedback", `{"helpful":false}`); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown memory got status %d", rec.Code)
	}
}

func TestSessionConsistencyWaitsForEarlierUnindexedWrites(t *testing.T) {
	store := memory.NewStore()
	ctx := context.Background()
	if err := store.Enqueue(ctx, models.Task{ID: "slow", QueueName: models.QueueIndexing, Status: models.TaskStatusPending, Payload: map[string]any{"tenant_id": "t-1", "event_id": int64(4)}}); err != nil {
		t.Fatal(err)
	}
	if err := store.AdvanceCheckpoint(ctx, "local-default", "t-1", 5, "active"); err != nil {
		t.Fatal(err)
	}
	srv := frontend.NewServer(frontend.Dependencies{Metadata: store, Lexical: lexicalAdapter{store: store}, Checkpoints: store, StoreTimeout: 20 * time.Millisecond})
	defer srv.Close()

	request := `{"query":"tea","consistency":"session","min_event_id":5}`
	if got := search(t, srv, request).DegradedStores; len(got) != 1 || got[0] != "checkpoint_wait" {
		t.Fatalf("event 4 is still unindexed, got degraded %v", got)
	}
	if err := store.Complete(ctx, "slow"); err != nil {
		t.Fatal(err)
	}
	if got := search(t, srv, request).DegradedStores; len(got) != 0 {
		t.Fatalf("got degraded %v want none", got)
	}
}

var _ storage.SessionStore = (*memory.Store)(nil)
