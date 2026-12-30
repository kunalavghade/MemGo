package milvus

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

func TestNewValidation(t *testing.T) {
	for _, raw := range []string{"", "not-a-url"} {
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
	var gotFilter string
	var gotDeleteFilter string

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v2/vectordb/collections/has":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]bool{"has": false}})
		case "/v2/vectordb/collections/create":
			createCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0})
		case "/v2/vectordb/entities/upsert":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0})
		case "/v2/vectordb/entities/search":
			var body struct {
				Filter string `json:"filter"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotFilter = body.Filter
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": []map[string]any{
					{"id": "mem-1", "distance": 0.91},
					{"id": "mem-2", "distance": 0.62},
				},
			})
		case "/v2/vectordb/entities/delete":
			var body struct {
				Filter string `json:"filter"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotDeleteFilter = body.Filter
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0})
		default:
			http.NotFound(w, r)
		}
	})

	store, err := New(Config{
		BaseURL: "http://milvus.local:19530",
		Token:   "milvus-token",
		Client:  newTestClient(handler),
	})
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	defer func() { _ = store.Close() }()

	ctx := context.Background()
	spec := storage.IndexSpec{
		Profile:    "high-recall",
		TenantID:   "t-1",
		ModelID:    "text-embedding-3-large",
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
		t.Fatalf("got %d create calls want 1", createCalls.Load())
	}
	if gotAuth != "Bearer milvus-token" {
		t.Fatalf("got auth %q want Bearer milvus-token", gotAuth)
	}

	err = store.UpsertBatch(ctx, spec, []storage.VectorRecord{{
		MemoryID:   "mem-1",
		TenantID:   "t-1",
		MemoryType: models.MemoryTypeSemantic,
		Version:    1,
		Embedding:  []float32{0.5, 0.5},
	}})
	if err != nil {
		t.Fatalf("upsert batch: %v", err)
	}

	hits, err := store.Search(ctx, spec, storage.VectorQuery{
		Embedding: []float32{0.5, 0.5},
		Limit:     2,
		Scope:     models.SearchScope{Metadata: map[string]any{"memory_type": "semantic"}},
	})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(hits) != 2 || hits[0].MemoryID != "mem-1" || hits[0].Source != "vector:milvus" {
		t.Fatalf("unexpected hits: %+v", hits)
	}
	if !strings.Contains(gotFilter, `tenant_id == "t-1"`) || !strings.Contains(gotFilter, `$meta["memory_type"] == "semantic"`) {
		t.Fatalf("unexpected filter expr: %q", gotFilter)
	}

	if err := store.DeleteBatch(ctx, spec, []string{"mem-1"}); err != nil {
		t.Fatalf("delete batch: %v", err)
	}
	if gotDeleteFilter != `id in ["mem-1"]` {
		t.Fatalf("got delete filter %q", gotDeleteFilter)
	}
}

func TestStoreSurfacesMilvusErrorCode(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 101, "message": "collection not loaded"})
	})
	store, err := New(Config{BaseURL: "http://milvus.local:19530", Client: newTestClient(handler)})
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	err = store.EnsureIndex(context.Background(), storage.IndexSpec{ModelID: "m", Dimensions: 2})
	if err == nil || !strings.Contains(err.Error(), "code 101") {
		t.Fatalf("got error %v want milvus error code 101", err)
	}
}

func TestFilterKeysCannotEscapeTheTenantCondition(t *testing.T) {
	spec := storage.IndexSpec{TenantID: "t-1"}
	expr, err := buildFilterExpr(spec, models.SearchScope{Metadata: map[string]any{`x"] == 1 || tenant_id != "`: "y"}})
	if err != nil {
		t.Fatal(err)
	}
	if want := `tenant_id == "t-1" && $meta["x\"] == 1 || tenant_id != \""] == "y"`; expr != want {
		t.Fatalf("got %s want %s", expr, want)
	}
	if _, err := buildFilterExpr(spec, models.SearchScope{Metadata: map[string]any{"x": []any{"y"}}}); !errors.Is(err, models.ErrInvalidInput) {
		t.Fatalf("got %v want ErrInvalidInput", err)
	}
}
