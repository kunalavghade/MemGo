//go:build integration

package qdrant

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
)

func TestIntegrationQdrantLifecycle(t *testing.T) {
	baseURL := os.Getenv("QDRANT_URL")
	if baseURL == "" {
		t.Skip("QDRANT_URL not set")
	}
	store, err := New(Config{
		BaseURL:      baseURL,
		APIKey:       os.Getenv("QDRANT_API_KEY"),
		Quantization: os.Getenv("QDRANT_QUANTIZATION"),
	})
	if err != nil {
		t.Fatalf("new qdrant store: %v", err)
	}
	defer func() { _ = store.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	spec := storage.IndexSpec{
		Profile:    "smoke-qdrant",
		TenantID:   "00000000-0000-4000-8000-000000000099",
		ModelID:    "smoke-3d",
		Dimensions: 3,
		Metric:     storage.MetricCosine,
		Isolation:  storage.IsolationSharedFilter,
	}
	if err := store.EnsureIndex(ctx, spec); err != nil {
		t.Fatalf("ensure index: %v", err)
	}
	id1 := "00000000-0000-4000-8000-000000000101"
	id2 := "00000000-0000-4000-8000-000000000102"
	err = store.UpsertBatch(ctx, spec, []storage.VectorRecord{
		{MemoryID: id1, TenantID: spec.TenantID, MemoryType: models.MemoryTypeSemantic, Version: 1, Embedding: []float32{1, 0, 0}},
		{MemoryID: id2, TenantID: spec.TenantID, MemoryType: models.MemoryTypeSemantic, Version: 1, Embedding: []float32{0, 1, 0}},
	})
	if err != nil {
		t.Fatalf("upsert batch: %v", err)
	}
	t.Cleanup(func() {
		_ = store.DeleteBatch(context.Background(), spec, []string{id1, id2})
	})

	hits, err := store.Search(ctx, spec, storage.VectorQuery{Embedding: []float32{1, 0, 0}, Limit: 2})
	if err != nil || len(hits) == 0 || hits[0].MemoryID != id1 {
		t.Fatalf("unexpected qdrant hits: hits=%+v err=%v", hits, err)
	}
}
