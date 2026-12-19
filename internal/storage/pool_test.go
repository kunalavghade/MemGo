package storage

import (
	"context"
	"errors"
	"testing"

	"github.com/kunalavghade/MemGo/internal/models"
)

type closableStubVector struct {
	name   string
	closed *int
}

func (s closableStubVector) Name() string                                                 { return s.name }
func (s closableStubVector) Capabilities() Capabilities                                   { return Capabilities{} }
func (s closableStubVector) EnsureIndex(context.Context, IndexSpec) error                 { return nil }
func (s closableStubVector) UpsertBatch(context.Context, IndexSpec, []VectorRecord) error { return nil }
func (s closableStubVector) DeleteBatch(context.Context, IndexSpec, []string) error       { return nil }
func (s closableStubVector) Search(context.Context, IndexSpec, VectorQuery) ([]models.ScoredHit, error) {
	return nil, nil
}
func (s closableStubVector) Close() error {
	if s.closed != nil {
		*s.closed++
	}
	return nil
}

func TestPoolOpenProfilesAndClose(t *testing.T) {
	var closedDefault, closedChroma, closedQdrant int
	reg := NewRegistry()
	reg.RegisterVector("chromadb", func(context.Context, map[string]any) (VectorStore, error) {
		return closableStubVector{name: "chromadb", closed: &closedChroma}, nil
	})
	reg.RegisterVector("qdrant", func(context.Context, map[string]any) (VectorStore, error) {
		return closableStubVector{name: "qdrant", closed: &closedQdrant}, nil
	})

	defaultStore := closableStubVector{name: "pgvector", closed: &closedDefault}
	pool := NewPool(reg, defaultStore)

	profiles := []Profile{
		{Name: "local-default", Vector: BackendConfig{Provider: "pgvector"}},
		{Name: "dev-chroma", Vector: BackendConfig{Provider: "chromadb", URL: "http://chromadb:8000"}},
		{Name: "high-throughput", Vector: BackendConfig{Provider: "qdrant", URL: "http://qdrant:6333"}},
	}

	if err := pool.OpenProfiles(context.Background(), profiles); err != nil {
		t.Fatalf("open profiles: %v", err)
	}
	if got := pool.Vector("local-default").Name(); got != "pgvector" {
		t.Fatalf("got %q want pgvector", got)
	}
	if got := pool.Vector("dev-chroma").Name(); got != "chromadb" {
		t.Fatalf("got %q want chromadb", got)
	}
	if got := pool.Vector("high-throughput").Name(); got != "qdrant" {
		t.Fatalf("got %q want qdrant", got)
	}
	if got := pool.Vector("unknown").Name(); got != "pgvector" {
		t.Fatalf("expected default fallback, got %q", got)
	}

	if err := pool.Close(); err != nil {
		t.Fatalf("close pool: %v", err)
	}
	if closedDefault != 0 || closedChroma != 1 || closedQdrant != 1 {
		t.Fatalf("unexpected close counts default=%d chroma=%d qdrant=%d", closedDefault, closedChroma, closedQdrant)
	}
}

func TestPoolOpenProfilesCleansUpOnError(t *testing.T) {
	var closedChroma int
	reg := NewRegistry()
	reg.RegisterVector("chromadb", func(context.Context, map[string]any) (VectorStore, error) {
		return closableStubVector{name: "chromadb", closed: &closedChroma}, nil
	})

	pool := NewPool(reg, nil)
	err := pool.OpenProfiles(context.Background(), []Profile{
		{Name: "dev-chroma", Vector: BackendConfig{Provider: "chromadb"}},
		{Name: "missing", Vector: BackendConfig{Provider: "milvus"}},
	})
	if !errors.Is(err, models.ErrUnsupportedDriver) {
		t.Fatalf("got error %v want ErrUnsupportedDriver", err)
	}
	if closedChroma != 1 {
		t.Fatalf("expected opened store to be closed on startup failure, closed=%d", closedChroma)
	}
}
