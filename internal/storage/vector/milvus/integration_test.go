//go:build integration

package milvus

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
)

func TestIntegrationMilvusLifecycle(t *testing.T) {
	baseURL := os.Getenv("MILVUS_URL")
	if baseURL == "" {
		t.Skip("MILVUS_URL not set")
	}
	store, err := New(Config{
		BaseURL: baseURL,
		Token:   os.Getenv("MILVUS_TOKEN"),
	})
	if err != nil {
		t.Fatalf("new milvus store: %v", err)
	}
	defer func() { _ = store.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	spec := storage.IndexSpec{
		Profile:    "smoke-milvus",
		TenantID:   "00000000-0000-4000-8000-000000000099",
		ModelID:    "smoke-3d",
		Dimensions: 3,
		Metric:     storage.MetricCosine,
		Isolation:  storage.IsolationSharedFilter,
	}
	if err := store.EnsureIndex(ctx, spec); err != nil {
		t.Fatalf("ensure index: %v", err)
	}
	err = store.UpsertBatch(ctx, spec, []storage.VectorRecord{
		{MemoryID: "smoke-1", TenantID: spec.TenantID, MemoryType: models.MemoryTypeSemantic, Version: 1, Embedding: []float32{1, 0, 0}},
		{MemoryID: "smoke-2", TenantID: spec.TenantID, MemoryType: models.MemoryTypeSemantic, Version: 1, Embedding: []float32{0, 1, 0}, Metadata: map[string]any{"topic": "drinks"}},
	})
	if err != nil {
		t.Fatalf("upsert batch: %v", err)
	}
	t.Cleanup(func() {
		_ = store.DeleteBatch(context.Background(), spec, []string{"smoke-1", "smoke-2"})
	})

	hits, err := store.Search(ctx, spec, storage.VectorQuery{Embedding: []float32{1, 0, 0}, Limit: 2})
	if err != nil || len(hits) == 0 || hits[0].MemoryID != "smoke-1" {
		t.Fatalf("unexpected milvus hits: hits=%+v err=%v", hits, err)
	}

	filtered, err := store.Search(ctx, spec, storage.VectorQuery{Embedding: []float32{1, 0, 0}, Limit: 2, Scope: models.SearchScope{Metadata: map[string]any{"topic": "drinks"}}})
	if err != nil || len(filtered) != 1 || filtered[0].MemoryID != "smoke-2" {
		t.Fatalf("metadata filter: hits=%+v err=%v", filtered, err)
	}
	other := spec
	other.TenantID = "00000000-0000-4000-8000-000000000098"
	if leaked, err := store.Search(ctx, other, storage.VectorQuery{Embedding: []float32{1, 0, 0}, Limit: 2}); err != nil || len(leaked) != 0 {
		t.Fatalf("other tenant sees hits=%+v err=%v", leaked, err)
	}
	if err := store.DeleteBatch(ctx, spec, []string{"smoke-1"}); err != nil {
		t.Fatalf("delete batch: %v", err)
	}
	if left, err := store.Search(ctx, spec, storage.VectorQuery{Embedding: []float32{1, 0, 0}, Limit: 2}); err != nil || len(left) != 1 || left[0].MemoryID != "smoke-2" {
		t.Fatalf("after delete: hits=%+v err=%v", left, err)
	}
}
