//go:build integration

package qdrant

import (
	"context"
	"net/http"
	"os"
	"testing"

	"github.com/kunalavghade/MemGo/internal/storage"
	"github.com/kunalavghade/MemGo/internal/storage/storagetest"
)

func TestIntegrationQdrant(t *testing.T) {
	baseURL := os.Getenv("QDRANT_URL")
	if baseURL == "" {
		t.Skip("QDRANT_URL not set")
	}
	open := func(t *testing.T) storage.VectorStore {
		store, err := New(Config{
			BaseURL:      baseURL,
			APIKey:       os.Getenv("QDRANT_API_KEY"),
			Quantization: os.Getenv("QDRANT_QUANTIZATION"),
		})
		if err != nil {
			t.Fatalf("new qdrant store: %v", err)
		}
		return store
	}
	storagetest.RunVectorStore(t, storagetest.VectorDriver{
		Open: open,
		WriteOlderVector: func(ctx context.Context, store storage.VectorStore, spec storage.IndexSpec, record storage.VectorRecord) error {
			if err := store.EnsureIndex(ctx, spec); err != nil {
				return err
			}
			return store.(*Store).doJSON(ctx, http.MethodPut, "/collections/"+collectionName(spec)+"/points?wait=true", map[string]any{
				"points": []map[string]any{{
					"id":      record.MemoryID,
					"vector":  record.Embedding,
					"payload": map[string]any{"tenant_id": record.TenantID, "memory_type": record.MemoryType, "version": record.Version},
				}},
			}, nil)
		},
	})
}
