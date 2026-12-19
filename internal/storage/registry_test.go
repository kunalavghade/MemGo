package storage

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/kunalavghade/MemGo/internal/models"
)

type stubVectorStore struct {
	name string
}

func (s stubVectorStore) Name() string                                                 { return s.name }
func (s stubVectorStore) Capabilities() Capabilities                                   { return Capabilities{} }
func (s stubVectorStore) EnsureIndex(context.Context, IndexSpec) error                 { return nil }
func (s stubVectorStore) UpsertBatch(context.Context, IndexSpec, []VectorRecord) error { return nil }
func (s stubVectorStore) DeleteBatch(context.Context, IndexSpec, []string) error       { return nil }
func (s stubVectorStore) Search(context.Context, IndexSpec, VectorQuery) ([]models.ScoredHit, error) {
	return nil, nil
}
func (s stubVectorStore) Close() error { return nil }

func TestRegistryVectorDrivers(t *testing.T) {
	reg := NewRegistry()
	reg.RegisterVector("qdrant", func(context.Context, map[string]any) (VectorStore, error) {
		return stubVectorStore{name: "qdrant"}, nil
	})
	reg.RegisterVector("chromadb", func(context.Context, map[string]any) (VectorStore, error) {
		return stubVectorStore{name: "chromadb"}, nil
	})

	got := reg.VectorDrivers()
	want := []string{"chromadb", "qdrant"}
	if !slices.Equal(got, want) {
		t.Fatalf("got drivers %v want %v", got, want)
	}

	store, err := reg.OpenVector(context.Background(), "chromadb", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if store.Name() != "chromadb" {
		t.Fatalf("got store %q want chromadb", store.Name())
	}

	_, err = reg.OpenVector(context.Background(), "milvus", nil)
	if !errors.Is(err, models.ErrUnsupportedDriver) {
		t.Fatalf("got error %v want ErrUnsupportedDriver", err)
	}
}

func TestRouterResolve(t *testing.T) {
	profiles := []Profile{
		{Name: "local-default", Vector: BackendConfig{Provider: "pgvector"}},
		{Name: "dev-chroma", Vector: BackendConfig{Provider: "chromadb"}},
		{Name: "high-throughput", Vector: BackendConfig{Provider: "qdrant"}},
	}
	rules := []RouteRule{
		{Match: RouteMatch{TenantID: "t-ent"}, Profile: "high-throughput"},
		{Match: RouteMatch{MemoryType: models.MemoryTypePreference}, Profile: "dev-chroma"},
	}

	router, err := NewRouter("local-default", profiles, rules)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	cases := []struct {
		name       string
		tenantID   string
		memoryType models.MemoryType
		want       string
	}{
		{name: "tenant rule wins", tenantID: "t-ent", memoryType: models.MemoryTypePreference, want: "high-throughput"},
		{name: "memory type rule", tenantID: "t-dev", memoryType: models.MemoryTypePreference, want: "dev-chroma"},
		{name: "fallback default", tenantID: "t-dev", memoryType: models.MemoryTypeEpisodic, want: "local-default"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := router.Resolve(tc.tenantID, tc.memoryType).Name; got != tc.want {
				t.Fatalf("got profile %q want %q", got, tc.want)
			}
		})
	}
}
