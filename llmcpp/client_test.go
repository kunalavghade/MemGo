package llmcpp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kunalavghade/MemGo/internal/models"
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
		{name: "empty base url", cfg: Config{Model: "bge-small"}},
		{name: "invalid base url", cfg: Config{BaseURL: "not-a-url", Model: "bge-small"}},
		{name: "empty model", cfg: Config{BaseURL: "http://localhost:8081"}},
		{name: "negative dimensions", cfg: Config{BaseURL: "http://localhost:8081", Model: "bge-small", Dimensions: -1}},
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

func TestEmbedBatchChunksAndReorders(t *testing.T) {
	var calls atomic.Int32
	var gotAuth string

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if r.URL.Path != "/v1/embeddings" {
			http.NotFound(w, r)
			return
		}
		calls.Add(1)
		var body struct {
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		data := make([]map[string]any, len(body.Input))
		for i := range body.Input {
			revIdx := len(body.Input) - 1 - i
			data[i] = map[string]any{
				"index":     revIdx,
				"embedding": []float32{float32(revIdx + 1), 0.5},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	})

	client, err := New(Config{
		BaseURL:    "http://llama.local:8081",
		Model:      "bge-small-en-v1.5",
		Dimensions: 2,
		APIKey:     "local-key",
		BatchSize:  2,
		Client:     newTestClient(handler),
	})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	defer func() { _ = client.Close() }()

	vecs, err := client.EmbedBatch(context.Background(), []string{"a", "b", "c"})
	if err != nil {
		t.Fatalf("embed batch: %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("got %d batch calls want 2", calls.Load())
	}
	if gotAuth != "Bearer local-key" {
		t.Fatalf("got auth %q want Bearer local-key", gotAuth)
	}
	if !slices.Equal(vecs[0], []float32{1, 0.5}) || !slices.Equal(vecs[1], []float32{2, 0.5}) || !slices.Equal(vecs[2], []float32{1, 0.5}) {
		t.Fatalf("unexpected reordered vectors: %+v", vecs)
	}
}

func TestEmbedBatchRejectsDimensionMismatch(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"index": 0, "embedding": []float32{0.1, 0.2, 0.3}},
			},
		})
	})

	client, err := New(Config{
		BaseURL:    "http://llama.local:8081",
		Model:      "bge-small",
		Dimensions: 2,
		Client:     newTestClient(handler),
	})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	_, err = client.EmbedBatch(context.Background(), []string{"hello"})
	if err == nil || !strings.Contains(err.Error(), "expected 2 dimensions got 3") {
		t.Fatalf("got error %v want dimension mismatch", err)
	}
}

func TestCompleteReturnsAssistantContent(t *testing.T) {
	var gotModel string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotModel = body.Model
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"role": "assistant", "content": `{"facts":["prefers Go"]}`}},
			},
		})
	})

	client, err := New(Config{
		BaseURL:   "http://llama.local:8081",
		Model:     "nomic-embed-text",
		ChatModel: "qwen2.5-3b",
		Client:    newTestClient(handler),
	})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}

	got, err := client.Complete(context.Background(), []ChatMessage{{Role: "user", Content: "extract"}})
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if gotModel != "qwen2.5-3b" {
		t.Fatalf("got chat model %q want qwen2.5-3b", gotModel)
	}
	if got != `{"facts":["prefers Go"]}` {
		t.Fatalf("got %q", got)
	}
}
