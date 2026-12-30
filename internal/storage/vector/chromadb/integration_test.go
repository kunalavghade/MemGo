//go:build integration

package chromadb

import (
	"context"
	"net/http"
	"os"
	"testing"

	"github.com/kunalavghade/MemGo/internal/storage"
	"github.com/kunalavghade/MemGo/internal/storage/storagetest"
)

func TestIntegrationChromaDB(t *testing.T) {
	baseURL := os.Getenv("CHROMADB_URL")
	if baseURL == "" {
		t.Skip("CHROMADB_URL not set")
	}
	open := func(t *testing.T) storage.VectorStore {
		store, err := New(Config{
			BaseURL:  baseURL,
			Tenant:   os.Getenv("CHROMADB_TENANT"),
			Database: os.Getenv("CHROMADB_DATABASE"),
			APIKey:   os.Getenv("CHROMADB_API_KEY"),
		})
		if err != nil {
			t.Fatalf("new chromadb store: %v", err)
		}
		return store
	}
	storagetest.RunVectorStore(t, storagetest.VectorDriver{
		Open: open,
		WriteOlderVector: func(ctx context.Context, store storage.VectorStore, spec storage.IndexSpec, record storage.VectorRecord) error {
			chroma := store.(*Store)
			collectionID, err := chroma.ensureCollectionID(ctx, spec)
			if err != nil {
				return err
			}
			return chroma.doJSON(ctx, http.MethodPost, chroma.collectionsPath()+"/"+collectionID+"/upsert", map[string]any{
				"ids":        []string{record.MemoryID},
				"embeddings": [][]float32{record.Embedding},
				"metadatas":  []map[string]any{{"tenant_id": record.TenantID, "memory_type": record.MemoryType, "version": record.Version}},
			}, nil)
		},
	})
}
