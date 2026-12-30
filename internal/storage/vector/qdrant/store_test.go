package qdrant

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
	cases := []struct {
		name string
		cfg  Config
	}{
		{name: "empty url", cfg: Config{}},
		{name: "invalid url", cfg: Config{BaseURL: "bad-url"}},
		{name: "unsupported quantization", cfg: Config{BaseURL: "http://qdrant.local:6333", Quantization: "fp4"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := New(tc.cfg)
			if !errors.Is(err, models.ErrInvalidInput) {
				t.Fatalf("got error %v want ErrInvalidInput", err)
			}
		})
	}
}

func TestStoreLifecycleQuantizationAndCaching(t *testing.T) {
	var createCalls atomic.Int32
	var gotAPIKey string
	var gotQuant map[string]any
	var gotFilter map[string]any
	var gotDeleteIDs []string

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAPIKey = r.Header.Get("api-key")
		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/collections/memgo_"):
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodPut && !strings.Contains(r.URL.Path, "/points"):
			createCalls.Add(1)
			var body struct {
				Quantization map[string]any `json:"quantization_config"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode create body: %v", err)
			}
			gotQuant = body.Quantization
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/points"):
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/points/query"):
			var body struct {
				Filter map[string]any `json:"filter"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode query body: %v", err)
			}
			gotFilter = body.Filter
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"result": map[string]any{
					"points": []map[string]any{
						{"id": "mem-1", "score": 0.92},
						{"id": "mem-2", "score": 0.71},
					},
				},
			})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/points/delete"):
			var body struct {
				Points []string `json:"points"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode delete body: %v", err)
			}
			gotDeleteIDs = body.Points
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	})

	store, err := New(Config{
		BaseURL:      "http://qdrant.local:6333",
		APIKey:       "qdrant-secret",
		Quantization: "int8",
		Client:       newTestClient(handler),
	})
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	defer func() { _ = store.Close() }()

	ctx := context.Background()
	spec := storage.IndexSpec{
		Profile:    "high-throughput",
		TenantID:   "t-1",
		ModelID:    "text-embedding-3-small",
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
	if gotQuant == nil {
		t.Fatalf("expected int8 quantization_config")
	}
	if gotAPIKey != "qdrant-secret" {
		t.Fatalf("got api-key %q want qdrant-secret", gotAPIKey)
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
		EfSearch:  64,
		Scope:     models.SearchScope{Metadata: map[string]any{"memory_type": "semantic"}},
	})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(hits) != 2 || hits[0].MemoryID != "mem-1" || hits[0].Source != "vector:qdrant" {
		t.Fatalf("unexpected hits: %+v", hits)
	}
	must, ok := gotFilter["must"].([]any)
	if !ok || len(must) != 2 {
		t.Fatalf("expected 2 must filter clauses, got %+v", gotFilter)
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
		Profile:    "high-throughput",
		ModelID:    "text-embedding-3-small",
		Dimensions: 1536,
		Metric:     storage.MetricCosine,
		Isolation:  storage.IsolationCollectionPerTenant,
	}
	a := base
	a.TenantID = "tenant-a"
	b := base
	b.TenantID = "tenant-b"
	if collectionName(a) == collectionName(b) {
		t.Fatalf("expected distinct collections per tenant")
	}
}

func TestQdrantConditionsAndScores(t *testing.T) {
	if _, ok := fieldCondition("ratio", 1.5)["range"]; !ok {
		t.Error("qdrant cannot match a fractional number, a range is needed")
	}
	if _, ok := fieldCondition("level", float64(2))["match"]; !ok {
		t.Error("a whole number must use match")
	}
	if near, far := pointScore(storage.MetricL2, 0), pointScore(storage.MetricL2, 2); near <= far {
		t.Errorf("a closer point must score higher, got %v and %v", near, far)
	}
}
