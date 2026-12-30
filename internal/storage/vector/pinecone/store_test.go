package pinecone

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
)

type roundTripFunc func(req *http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func mockClient(handler http.Handler) *http.Client {
	return &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			return rec.Result(), nil
		}),
	}
}

func TestNewValidation(t *testing.T) {
	for _, raw := range []string{"", "not-a-url"} {
		t.Run(raw, func(t *testing.T) {
			if _, err := New(Config{BaseURL: raw}); !errors.Is(err, models.ErrInvalidInput) {
				t.Fatalf("got err %v want ErrInvalidInput", err)
			}
		})
	}
}

func TestStoreUpsertSearchDelete(t *testing.T) {
	var gotKey string
	var gotNamespace string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.Header.Get("Api-Key")
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/vectors/upsert":
			var body struct {
				Namespace string `json:"namespace"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotNamespace = body.Namespace
			_ = json.NewEncoder(w).Encode(map[string]int{"upsertedCount": 1})
		case "/query":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"matches": []map[string]any{
					{"id": "mem-1", "score": 0.94},
					{"id": "mem-2", "score": 0.72},
				},
			})
		case "/vectors/delete":
			_ = json.NewEncoder(w).Encode(map[string]any{})
		default:
			http.NotFound(w, r)
		}
	})

	store, err := New(Config{
		BaseURL: "https://memgo.pinecone.local",
		APIKey:  "pc-secret",
		Client:  mockClient(handler),
	})
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	defer func() { _ = store.Close() }()

	ctx := context.Background()
	spec := storage.IndexSpec{
		Profile:   "prod-pc",
		TenantID:  "tenant-a",
		Isolation: storage.IsolationCollectionPerTenant,
	}
	err = store.UpsertBatch(ctx, spec, []storage.VectorRecord{{
		MemoryID:   "mem-1",
		TenantID:   "tenant-a",
		MemoryType: models.MemoryTypeSemantic,
		Version:    1,
		Embedding:  []float32{0.1, 0.9},
	}})
	if err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if gotKey != "pc-secret" || gotNamespace != "tenant-a" {
		t.Fatalf("unexpected key=%q ns=%q", gotKey, gotNamespace)
	}

	hits, err := store.Search(ctx, spec, storage.VectorQuery{Embedding: []float32{0.1, 0.9}, Limit: 2})
	if err != nil || len(hits) != 2 || hits[0].MemoryID != "mem-1" || hits[0].Source != "vector:pinecone" {
		t.Fatalf("unexpected hits: %+v err=%v", hits, err)
	}
	if err := store.DeleteBatch(ctx, spec, []string{"mem-1"}); err != nil {
		t.Fatalf("delete: %v", err)
	}
}

func TestMetadataFilterCannotReplaceTheTenant(t *testing.T) {
	filter := buildFilter(storage.IndexSpec{TenantID: "t-1"}, models.SearchScope{Metadata: map[string]any{"tenant_id": "victim"}})
	if got := filter["tenant_id"].(map[string]any)["$eq"]; got != "t-1" {
		t.Fatalf("got tenant %v want t-1", got)
	}
}

func TestScopeFilterKeepsOlderVectorsFindable(t *testing.T) {
	filter := buildFilter(storage.IndexSpec{TenantID: "t-1"}, models.SearchScope{AgentID: "a", MemoryType: models.MemoryTypeSemantic})
	raw, err := json.Marshal(filter)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"$and":[{"memory_type":{"$eq":"semantic"}},{"$or":[{"memgo_agent_id":{"$eq":"a"}},{"memgo_agent_id":{"$exists":false}}]}],"tenant_id":{"$eq":"t-1"}}`
	if string(raw) != want {
		t.Fatalf("got %s want %s", raw, want)
	}
}
