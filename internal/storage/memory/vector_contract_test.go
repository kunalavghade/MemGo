package memory_test

import (
	"context"
	"testing"

	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
	"github.com/kunalavghade/MemGo/internal/storage/memory"
	"github.com/kunalavghade/MemGo/internal/storage/storagetest"
)

type indexedStore struct{ *memory.Store }

func (s indexedStore) UpsertBatch(ctx context.Context, spec storage.IndexSpec, records []storage.VectorRecord) error {
	for _, record := range records {
		if _, err := s.Create(ctx, models.Memory{ID: record.MemoryID, TenantID: record.TenantID, Metadata: record.Metadata}); err != nil {
			return err
		}
	}
	return s.Store.UpsertBatch(ctx, spec, records)
}

func TestVectorStoreContract(t *testing.T) {
	storagetest.RunVectorStore(t, func(*testing.T) storage.VectorStore { return indexedStore{memory.NewStore()} })
}
