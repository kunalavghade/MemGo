package llm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/kunalavghade/MemGo/internal/models"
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

func TestRegistryListsAllProviders(t *testing.T) {
	got := DefaultRegistry().Providers()
	want := []string{"cohere", "gemini", "huggingface", "llamacpp", "ollama", "openai"}
	if !slices.Equal(got, want) {
		t.Fatalf("got providers %v want %v", got, want)
	}
	if _, err := DefaultRegistry().OpenEmbedder(Config{Provider: "unknown"}); !errors.Is(err, models.ErrUnsupportedDriver) {
		t.Fatalf("got err %v want ErrUnsupportedDriver", err)
	}
}

func TestProvidersEmbedBatch(t *testing.T) {
	cases := []struct {
		name     string
		cfg      Config
		wantPath string
		wantHdr  string
		wantVal  string
		respBody any
	}{
		{
			name:     "ollama native",
			cfg:      Config{Provider: "ollama", BaseURL: "http://ollama.local:11434", Model: "nomic-embed-text", Dimensions: 2},
			wantPath: "/api/embed",
			respBody: map[string]any{"embeddings": [][]float32{{0.1, 0.2}, {0.3, 0.4}}},
		},
		{
			name:     "gemini",
			cfg:      Config{Provider: "gemini", BaseURL: "http://gemini.local", Model: "text-embedding-004", Dimensions: 2, APIKey: "g-key"},
			wantPath: "/v1beta/models/text-embedding-004:batchEmbedContents",
			wantHdr:  "x-goog-api-key",
			wantVal:  "g-key",
			respBody: map[string]any{"embeddings": []map[string]any{{"values": []float32{0.1, 0.2}}, {"values": []float32{0.3, 0.4}}}},
		},
		{
			name:     "cohere",
			cfg:      Config{Provider: "cohere", BaseURL: "http://cohere.local", Model: "embed-english-v3.0", Dimensions: 2, APIKey: "c-key"},
			wantPath: "/v2/embed",
			wantHdr:  "Authorization",
			wantVal:  "Bearer c-key",
			respBody: map[string]any{"embeddings": map[string]any{"float": [][]float32{{0.1, 0.2}, {0.3, 0.4}}}},
		},
		{
			name:     "huggingface tei",
			cfg:      Config{Provider: "huggingface", BaseURL: "http://tei.local:8080", Model: "bge-small", Dimensions: 2, APIKey: "hf-key"},
			wantPath: "/embed",
			wantHdr:  "Authorization",
			wantVal:  "Bearer hf-key",
			respBody: [][]float32{{0.1, 0.2}, {0.3, 0.4}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotPath string
			var gotHdr string
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.Path
				if tc.wantHdr != "" {
					gotHdr = r.Header.Get(tc.wantHdr)
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(tc.respBody)
			})
			cfg := tc.cfg
			cfg.Client = mockClient(handler)
			emb, err := DefaultRegistry().OpenEmbedder(cfg)
			if err != nil {
				t.Fatalf("open embedder: %v", err)
			}
			defer func() { _ = emb.Close() }()

			vecs, err := emb.EmbedBatch(context.Background(), []string{"first", "second"})
			if err != nil {
				t.Fatalf("embed batch: %v", err)
			}
			if gotPath != tc.wantPath {
				t.Fatalf("got path %q want %q", gotPath, tc.wantPath)
			}
			if tc.wantHdr != "" && gotHdr != tc.wantVal {
				t.Fatalf("got header %s=%q want %q", tc.wantHdr, gotHdr, tc.wantVal)
			}
			if len(vecs) != 2 || len(vecs[0]) != 2 {
				t.Fatalf("unexpected vectors: %+v", vecs)
			}
		})
	}
}
