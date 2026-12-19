//go:build integration

package chromadb

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
)

func TestIntegrationChromaDBLifecycle(t *testing.T) {
	baseURL := os.Getenv("CHROMADB_URL")
	if baseURL == "" {
		t.Skip("CHROMADB_URL not set")
	}
	store, err := New(Config{
		BaseURL:  baseURL,
		Tenant:   os.Getenv("CHROMADB_TENANT"),
		Database: os.Getenv("CHROMADB_DATABASE"),
		APIKey:   os.Getenv("CHROMADB_API_KEY"),
	})
	if err != nil {
		t.Fatalf("new chromadb store: %v", err)
	}
	defer func() { _ = store.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	spec := storage.IndexSpec{
		Profile:    "smoke-chroma",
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
		{MemoryID: "smoke-2", TenantID: spec.TenantID, MemoryType: models.MemoryTypeSemantic, Version: 1, Embedding: []float32{0, 1, 0}},
	})
	if err != nil {
		t.Fatalf("upsert batch: %v", err)
	}
	t.Cleanup(func() {
		_ = store.DeleteBatch(context.Background(), spec, []string{"smoke-1", "smoke-2"})
	})

	hits, err := store.Search(ctx, spec, storage.VectorQuery{Embedding: []float32{1, 0, 0}, Limit: 2})
	if err != nil || len(hits) == 0 || hits[0].MemoryID != "smoke-1" {
		t.Fatalf("unexpected chromadb hits: hits=%+v err=%v", hits, err)
	}
}
