package frontend

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kunalavghade/MemGo/internal/models"
)

type roundTripFunc func(req *http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestHTTPRerankerReordersResults(t *testing.T) {
	var gotAuth string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if r.URL.Path != "/v1/rerank" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"results": []map[string]any{
				{"index": 1, "relevance_score": 0.95},
				{"index": 0, "relevance_score": 0.20},
			},
		})
	})

	reranker, err := NewHTTPReranker(HTTPRerankerConfig{
		BaseURL: "http://rerank.local:8082",
		Model:   "bge-reranker-base",
		APIKey:  "rk-secret",
		Client: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, req)
				return rec.Result(), nil
			}),
		},
	})
	if err != nil {
		t.Fatalf("new reranker: %v", err)
	}

	items := []models.RankedMemory{
		{Memory: models.Memory{ID: "m-1", Content: "less relevant"}, Score: 0.9},
		{Memory: models.Memory{ID: "m-2", Content: "most relevant"}, Score: 0.4},
	}
	got, err := reranker.Rerank(context.Background(), "query", items)
	if err != nil {
		t.Fatalf("rerank: %v", err)
	}
	if gotAuth != "Bearer rk-secret" {
		t.Fatalf("got auth %q want Bearer rk-secret", gotAuth)
	}
	if len(got) != 2 || got[0].Memory.ID != "m-2" || got[0].Score != 0.95 {
		t.Fatalf("unexpected reranked items: %+v", got)
	}
}

func TestNewHTTPRerankerValidation(t *testing.T) {
	if _, err := NewHTTPReranker(HTTPRerankerConfig{}); !errors.Is(err, models.ErrInvalidInput) {
		t.Fatalf("got err %v want ErrInvalidInput", err)
	}
}
