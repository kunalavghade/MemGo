//go:build integration

package milvus

import (
	"context"
	"os"
	"testing"

	"github.com/kunalavghade/MemGo/internal/storage"
	"github.com/kunalavghade/MemGo/internal/storage/storagetest"
)

func TestIntegrationMilvus(t *testing.T) {
	baseURL := os.Getenv("MILVUS_URL")
	if baseURL == "" {
		t.Skip("MILVUS_URL not set")
	}
	open := func(t *testing.T) storage.VectorStore {
		store, err := New(Config{
			BaseURL: baseURL,
			Token:   os.Getenv("MILVUS_TOKEN"),
		})
		if err != nil {
			t.Fatalf("new milvus store: %v", err)
		}
		return store
	}
	storagetest.RunVectorStore(t, storagetest.VectorDriver{
		Open: open,
		WriteOlderVector: func(ctx context.Context, store storage.VectorStore, spec storage.IndexSpec, record storage.VectorRecord) error {
			if err := store.EnsureIndex(ctx, spec); err != nil {
				return err
			}
			return store.(*Store).doJSON(ctx, "/v2/vectordb/entities/upsert", map[string]any{
				"collectionName": collectionName(spec),
				"data": []map[string]any{{
					"id":          record.MemoryID,
					"vector":      record.Embedding,
					"tenant_id":   record.TenantID,
					"memory_type": record.MemoryType,
					"version":     record.Version,
				}},
			}, nil)
		},
	})
}
