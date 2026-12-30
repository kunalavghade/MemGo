package weaviate

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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

func TestStoreLifecycle(t *testing.T) {
	var createdClass bool
	var gotAuth string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/schema/MemGoMemory":
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/schema":
			createdClass = true
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/batch/objects":
			_ = json.NewEncoder(w).Encode([]map[string]any{})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/graphql":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"Get": map[string]any{
						"MemGoMemory": []map[string]any{
							{"memory_id": "mem-1", "_additional": map[string]float64{"distance": 0.25}},
						},
					},
				},
			})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/objects/MemGoMemory/"):
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	})

	store, err := New(Config{
		BaseURL: "http://weaviate.local:8080",
		APIKey:  "wv-key",
		Client:  mockClient(handler),
	})
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	defer func() { _ = store.Close() }()

	ctx := context.Background()
	spec := storage.IndexSpec{TenantID: "t-1"}
	err = store.UpsertBatch(ctx, spec, []storage.VectorRecord{{
		MemoryID:   "mem-1",
		TenantID:   "t-1",
		MemoryType: models.MemoryTypeSemantic,
		Version:    1,
		Embedding:  []float32{0.3, 0.7},
	}})
	if err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if !createdClass || gotAuth != "Bearer wv-key" {
		t.Fatalf("createdClass=%v auth=%q", createdClass, gotAuth)
	}

	hits, err := store.Search(ctx, spec, storage.VectorQuery{Embedding: []float32{0.3, 0.7}, Limit: 2})
	if err != nil || len(hits) != 1 || hits[0].MemoryID != "mem-1" || hits[0].Score != 0.75 || hits[0].Source != "vector:weaviate" {
		t.Fatalf("unexpected hits: %+v err=%v", hits, err)
	}
	if err := store.DeleteBatch(ctx, spec, []string{"mem-1"}); err != nil {
		t.Fatalf("delete: %v", err)
	}
}

func TestErrorsInsideSuccessfulResponsesAreReported(t *testing.T) {
	store, err := New(Config{BaseURL: "http://weaviate.local:8080", Client: mockClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/batch/objects":
			_, _ = w.Write([]byte(`[{"id":"mem-1","result":{"errors":{"error":[{"message":"wrong vector length"}]}}}]`))
		case "/v1/graphql":
			_, _ = w.Write([]byte(`{"errors":[{"message":"no such class"}]}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))})
	if err != nil {
		t.Fatal(err)
	}
	spec := storage.IndexSpec{TenantID: "t-1"}
	if err := store.UpsertBatch(t.Context(), spec, []storage.VectorRecord{{MemoryID: "mem-1", Embedding: []float32{1}}}); err == nil || !strings.Contains(err.Error(), "wrong vector length") {
		t.Errorf("upsert: got %v", err)
	}
	if _, err := store.Search(t.Context(), spec, storage.VectorQuery{Embedding: []float32{1}}); err == nil || !strings.Contains(err.Error(), "no such class") {
		t.Errorf("search: got %v", err)
	}
}

func TestOlderClassGainsTokensAndKeepsItsVectorsFindable(t *testing.T) {
	var addedProperty string
	store, err := New(Config{BaseURL: "http://weaviate.local:8080", Client: mockClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body []byte
		if r.Body != nil {
			body, _ = io.ReadAll(r.Body)
		}
		switch {
		case r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"class":"MemGoMemory","properties":[{"name":"memory_id"}]}`))
		case strings.HasSuffix(r.URL.Path, "/properties"):
			addedProperty = string(body)
		case strings.Contains(string(body), "operator:And"):
			_, _ = w.Write([]byte(`{"data":{"Get":{"MemGoMemory":[{"memory_id":"mine","filter_tokens":["x"],"_additional":{"distance":0.5}}]}}}`))
		default:
			_, _ = w.Write([]byte(`{"data":{"Get":{"MemGoMemory":[
				{"memory_id":"theirs","filter_tokens":["y"],"_additional":{"distance":0.1}},
				{"memory_id":"older","filter_tokens":null,"_additional":{"distance":0.25}}]}}}`))
		}
	}))})
	if err != nil {
		t.Fatal(err)
	}
	hits, err := store.Search(t.Context(), storage.IndexSpec{TenantID: "t-1"}, storage.VectorQuery{
		Embedding: []float32{1}, Scope: models.SearchScope{AgentID: "a"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(addedProperty, tokensProperty) {
		t.Errorf("the older class did not gain %s: %q", tokensProperty, addedProperty)
	}
	if len(hits) != 2 || hits[0].MemoryID != "older" || hits[1].MemoryID != "mine" {
		t.Fatalf("got %+v want older then mine", hits)
	}
}
