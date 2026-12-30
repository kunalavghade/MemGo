package chromadb

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
)

type roundTripFunc func(req *http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func newTestClient(handler http.Handler) *http.Client {
	return &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			return rec.Result(), nil
		}),
	}
}

func TestNewValidatesBaseURL(t *testing.T) {
	cases := []string{"", "not-a-url", "://bad"}
	for _, raw := range cases {
		t.Run(raw, func(t *testing.T) {
			_, err := New(Config{BaseURL: raw})
			if !errors.Is(err, models.ErrInvalidInput) {
				t.Fatalf("got error %v want ErrInvalidInput", err)
			}
		})
	}
}

func TestStoreLifecycleAndCaching(t *testing.T) {
	var createCalls atomic.Int32
	var gotAuth string
	var gotWhere map[string]any
	var gotDeleteIDs []string

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2/tenants/default_tenant/databases/default_database/collections":
			createCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"id": "col-123"})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/col-123/upsert"):
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode upsert body: %v", err)
			}
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/col-123/query"):
			var body struct {
				Where map[string]any `json:"where"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode query body: %v", err)
			}
			gotWhere = body.Where
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ids":       [][]string{{"mem-1", "mem-2"}},
				"distances": [][]float64{{0.1, 0.4}},
			})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/col-123/delete"):
			var body struct {
				IDs []string `json:"ids"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode delete body: %v", err)
			}
			gotDeleteIDs = body.IDs
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	})

	store, err := New(Config{
		BaseURL: "http://chromadb.local:8000",
		APIKey:  "secret-key",
		Client:  newTestClient(handler),
	})
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	defer func() { _ = store.Close() }()

	ctx := context.Background()
	spec := storage.IndexSpec{
		Profile:    "dev-chroma",
		TenantID:   "t-1",
		ModelID:    "nomic-embed-text",
		Dimensions: 2,
		Metric:     storage.MetricCosine,
		Isolation:  storage.IsolationSharedFilter,
	}

	if err := store.EnsureIndex(ctx, spec); err != nil {
		t.Fatalf("ensure index: %v", err)
	}
	if err := store.EnsureIndex(ctx, spec); err != nil {
		t.Fatalf("second ensure index: %v", err)
	}
	if createCalls.Load() != 1 {
		t.Fatalf("got %d collection create calls want 1", createCalls.Load())
	}

	err = store.UpsertBatch(ctx, spec, []storage.VectorRecord{{
		MemoryID:   "mem-1",
		TenantID:   "t-1",
		MemoryType: models.MemoryTypePreference,
		Version:    1,
		Embedding:  []float32{0.5, 0.5},
	}})
	if err != nil {
		t.Fatalf("upsert batch: %v", err)
	}
	if gotAuth != "Bearer secret-key" {
		t.Fatalf("got auth %q want Bearer secret-key", gotAuth)
	}

	hits, err := store.Search(ctx, spec, storage.VectorQuery{
		Embedding: []float32{0.5, 0.5},
		Limit:     2,
		Scope:     models.SearchScope{Metadata: map[string]any{"memory_type": "preference"}},
	})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(hits) != 2 || hits[0].MemoryID != "mem-1" || hits[0].Source != "vector:chromadb" {
		t.Fatalf("unexpected hits: %+v", hits)
	}
	if hits[0].Score <= hits[1].Score {
		t.Fatalf("expected descending scores, got %+v", hits)
	}
	if _, ok := gotWhere["$and"]; !ok {
		t.Fatalf("expected $and filter combining tenant_id and user filter, got %+v", gotWhere)
	}

	if err := store.DeleteBatch(ctx, spec, []string{"mem-1"}); err != nil {
		t.Fatalf("delete batch: %v", err)
	}
	if len(gotDeleteIDs) != 1 || gotDeleteIDs[0] != "mem-1" {
		t.Fatalf("got delete ids %v want [mem-1]", gotDeleteIDs)
	}
}

func TestCollectionNameIsolatesTenants(t *testing.T) {
	base := storage.IndexSpec{
		Profile:    "dev-chroma",
		ModelID:    "nomic",
		Dimensions: 768,
		Metric:     storage.MetricCosine,
		Isolation:  storage.IsolationCollectionPerTenant,
	}
	t1 := base
	t1.TenantID = "tenant-a"
	t2 := base
	t2.TenantID = "tenant-b"

	if collectionName(t1) == collectionName(t2) {
		t.Fatalf("expected distinct collection names per tenant")
	}

	t1.Isolation = storage.IsolationSharedFilter
	t2.Isolation = storage.IsolationSharedFilter
	if collectionName(t1) != collectionName(t2) {
		t.Fatalf("expected shared collection name under shared_filter")
	}
}

func TestStoreReturnsServerError(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("backend unavailable"))
	})

	store, err := New(Config{
		BaseURL: "http://chromadb.local:8000",
		Client:  newTestClient(handler),
	})
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	err = store.EnsureIndex(context.Background(), storage.IndexSpec{ModelID: "m", Dimensions: 2})
	if err == nil || !strings.Contains(err.Error(), "status 500") {
		t.Fatalf("got error %v want status 500", err)
	}
}
