package sdk_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kunalavghade/MemGo/internal/frontend"
	"github.com/kunalavghade/MemGo/internal/history"
	"github.com/kunalavghade/MemGo/internal/matching"
	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
	"github.com/kunalavghade/MemGo/internal/storage/memory"
	"github.com/kunalavghade/MemGo/pkg/sdk"
)

type roundTripFunc func(req *http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type lexicalAdapter struct {
	store *memory.Store
}

func (a lexicalAdapter) Name() string                       { return a.store.Name() }
func (a lexicalAdapter) Capabilities() storage.Capabilities { return a.store.Capabilities() }
func (a lexicalAdapter) UpsertBatch(ctx context.Context, tenantID string, docs []models.LexicalDoc) error {
	return a.store.UpsertLexicalBatch(ctx, tenantID, docs)
}
func (a lexicalAdapter) DeleteBatch(ctx context.Context, tenantID string, ids []string) error {
	return a.store.DeleteLexicalBatch(ctx, tenantID, ids)
}
func (a lexicalAdapter) Search(ctx context.Context, tenantID string, query storage.LexicalQuery) ([]models.ScoredHit, error) {
	return a.store.SearchLexical(ctx, tenantID, query)
}
func (a lexicalAdapter) Close() error { return nil }

func newInProcessClient(t *testing.T, tenantID string, handler http.Handler) *sdk.Client {
	t.Helper()
	httpClient := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			return rec.Result(), nil
		}),
	}
	client, err := sdk.NewClient(sdk.Options{
		BaseURL:  "http://memgo.local:8080",
		TenantID: tenantID,
		Client:   httpClient,
	})
	if err != nil {
		t.Fatalf("new sdk client: %v", err)
	}
	return client
}

func TestNewClientValidation(t *testing.T) {
	for _, raw := range []string{"", "not-a-url"} {
		t.Run(raw, func(t *testing.T) {
			_, err := sdk.NewClient(sdk.Options{BaseURL: raw})
			if !errors.Is(err, sdk.ErrInvalidConfig) {
				t.Fatalf("got error %v want ErrInvalidConfig", err)
			}
		})
	}
}

func TestClientCRUDAndSearchAgainstServer(t *testing.T) {
	store := memory.NewStore()
	srv := frontend.NewServer(frontend.Dependencies{
		Metadata:    store,
		Lexical:     lexicalAdapter{store: store},
		History:     history.NewService(store),
		Matching:    matching.NewService(store),
		Checkpoints: store,
	})
	client := newInProcessClient(t, "tenant-1", srv.Handler())
	defer func() { _ = client.Close() }()

	ctx := context.Background()
	created, err := client.Create(ctx, sdk.CreateRequest{
		MemoryType: sdk.MemoryTypePreference,
		Content:    "prefers Go concurrency",
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if created.Memory.TenantID != "tenant-1" || created.EventID != 1 {
		t.Fatalf("unexpected created response: %+v", created)
	}

	got, err := client.Get(ctx, created.Memory.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Content != "prefers Go concurrency" {
		t.Fatalf("got content %q", got.Content)
	}

	updatedContent := "prefers Go channels"
	updated, err := client.Update(ctx, created.Memory.ID, sdk.UpdateRequest{
		ExpectedVersion: 1,
		Content:         &updatedContent,
	})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if updated.Memory.Version != 2 || updated.Memory.Content != updatedContent {
		t.Fatalf("unexpected updated memory: %+v", updated.Memory)
	}

	_, err = client.Update(ctx, created.Memory.ID, sdk.UpdateRequest{
		ExpectedVersion: 1,
		Content:         &updatedContent,
	})
	if !errors.Is(err, sdk.ErrConflict) {
		t.Fatalf("got error %v want ErrConflict", err)
	}

	if err := store.UpsertLexicalBatch(ctx, "tenant-1", []models.LexicalDoc{{
		MemoryID:   updated.Memory.ID,
		TenantID:   "tenant-1",
		MemoryType: models.MemoryTypePreference,
		Version:    2,
		Content:    updated.Memory.Content,
	}}); err != nil {
		t.Fatalf("upsert lexical: %v", err)
	}
	if err := store.AdvanceCheckpoint(ctx, "local-default", "tenant-1", updated.EventID, "active"); err != nil {
		t.Fatalf("advance checkpoint: %v", err)
	}

	results, err := client.Search(ctx, sdk.SearchRequest{
		Query:       "channels",
		Limit:       5,
		Consistency: sdk.ConsistencySession,
		MinEventID:  updated.EventID,
	})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(results.Items) != 1 || results.Items[0].Memory.ID != created.Memory.ID {
		t.Fatalf("unexpected search results: %+v", results)
	}

	rated, err := client.Feedback(ctx, created.Memory.ID, true)
	if err != nil || rated.FeedbackScore <= 0 {
		t.Fatalf("got feedback %+v err=%v want a positive score", rated, err)
	}

	if _, err := client.Delete(ctx, created.Memory.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	hist, err := client.History(ctx, created.Memory.ID)
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if len(hist.Events) != 3 {
		t.Fatalf("got %d history events want 3", len(hist.Events))
	}
	_, err = client.Get(ctx, created.Memory.ID)
	if !errors.Is(err, sdk.ErrNotFound) {
		t.Fatalf("got error %v want ErrNotFound", err)
	}

	extracted, err := client.ExtractAsync(ctx, sdk.ExtractRequest{Text: "User likes Go"})
	if err != nil {
		t.Fatalf("extract async: %v", err)
	}
	if extracted.TaskID == "" || extracted.QueueName != models.QueueExtraction {
		t.Fatalf("unexpected extract response: %+v", extracted)
	}
}
