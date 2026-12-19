package neo4j

import (
	"context"
	"encoding/json"
	"errors"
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

func TestStoreUpsertTraverseAndDelete(t *testing.T) {
	var statements []string
	var gotAuth string

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if r.URL.Path != "/db/neo4j/query/v2" {
			http.NotFound(w, r)
			return
		}
		var body struct {
			Statement string `json:"statement"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		statements = append(statements, body.Statement)

		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(body.Statement, "RETURN target.id") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"values": [][]any{{"mem-2", 1.0}, {"mem-3", 0.5}},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"values": [][]any{}}})
	})

	store, err := New(Config{
		BaseURL:  "http://neo4j.local:7474",
		Username: "neo4j",
		Password: "secret",
		Client:   newTestClient(handler),
	})
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	defer func() { _ = store.Close() }()

	ctx := context.Background()
	err = store.UpsertEdges(ctx, "t-1", []models.Edge{{
		MemoryID:        "mem-1",
		RelatedMemoryID: "mem-2",
		RelationType:    "RELATED_TO",
	}})
	if err != nil {
		t.Fatalf("upsert edges: %v", err)
	}
	if !strings.HasPrefix(gotAuth, "Basic ") {
		t.Fatalf("expected Basic auth header, got %q", gotAuth)
	}

	hits, err := store.Traverse(ctx, "t-1", []string{"mem-1"}, 2, 10)
	if err != nil {
		t.Fatalf("traverse: %v", err)
	}
	if len(hits) != 2 || hits[0].MemoryID != "mem-2" || hits[0].Source != "graph:neo4j" {
		t.Fatalf("unexpected hits: %+v", hits)
	}

	if err := store.DeleteMemory(ctx, "t-1", "mem-1"); err != nil {
		t.Fatalf("delete memory: %v", err)
	}
	if len(statements) != 3 {
		t.Fatalf("got %d statements want 3", len(statements))
	}
	if store.Capabilities().MaxBatchSize != 500 {
		t.Fatalf("unexpected capabilities: %+v", store.Capabilities())
	}
	_ = storage.IsolationSharedFilter
}

func TestUpsertEdgesRejectsInjectionRelationType(t *testing.T) {
	store, err := New(Config{BaseURL: "http://neo4j.local:7474", Client: newTestClient(http.NotFoundHandler())})
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	err = store.UpsertEdges(context.Background(), "t-1", []models.Edge{{
		MemoryID:        "mem-1",
		RelatedMemoryID: "mem-2",
		RelationType:    "BAD]->(x) DETACH DELETE x //",
	}})
	if !errors.Is(err, models.ErrInvalidInput) {
		t.Fatalf("got error %v want ErrInvalidInput", err)
	}
}

func TestStoreSurfacesNeo4jQueryErrors(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"errors": []map[string]string{
				{"code": "Neo.ClientError.Statement.SyntaxError", "message": "bad syntax"},
			},
		})
	})
	store, err := New(Config{BaseURL: "http://neo4j.local:7474", Client: newTestClient(handler)})
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	err = store.DeleteMemory(context.Background(), "t-1", "mem-1")
	if err == nil || !strings.Contains(err.Error(), "SyntaxError") {
		t.Fatalf("got error %v want SyntaxError", err)
	}
}
