//go:build integration

package weaviate

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kunalavghade/MemGo/internal/storage"
	"github.com/kunalavghade/MemGo/internal/storage/storagetest"
)

func TestIntegrationWeaviate(t *testing.T) {
	baseURL := os.Getenv("WEAVIATE_URL")
	if baseURL == "" {
		t.Skip("WEAVIATE_URL not set")
	}
	run := fmt.Sprintf("_%d", time.Now().UnixNano())
	class := func(t *testing.T) string {
		return "Contract" + strings.NewReplacer("/", "_", "-", "_").Replace(t.Name()) + run
	}
	open := func(t *testing.T) storage.VectorStore {
		store, err := New(Config{
			BaseURL: baseURL,
			APIKey:  os.Getenv("WEAVIATE_API_KEY"),
			Class:   class(t),
		})
		if err != nil {
			t.Fatalf("new weaviate store: %v", err)
		}
		return store
	}
	storagetest.RunVectorStore(t, storagetest.VectorDriver{
		Open: open,
		WriteOlderVector: func(ctx context.Context, store storage.VectorStore, spec storage.IndexSpec, record storage.VectorRecord) error {
			weaviate := store.(*Store)
			err := weaviate.doJSON(ctx, http.MethodPost, "/v1/schema", map[string]any{
				"class":      weaviate.class,
				"vectorizer": "none",
				"properties": []map[string]any{
					{"name": "memory_id", "dataType": []string{"text"}},
					{"name": "tenant_id", "dataType": []string{"text"}, "tokenization": "field"},
					{"name": "memory_type", "dataType": []string{"text"}},
					{"name": "version", "dataType": []string{"int"}},
				},
			}, nil)
			if err != nil {
				return err
			}
			return weaviate.doJSON(ctx, http.MethodPost, "/v1/objects", map[string]any{
				"class":  weaviate.class,
				"id":     record.MemoryID,
				"vector": record.Embedding,
				"properties": map[string]any{
					"memory_id": record.MemoryID, "tenant_id": record.TenantID, "memory_type": record.MemoryType, "version": record.Version,
				},
			}, nil)
		},
	})
}
