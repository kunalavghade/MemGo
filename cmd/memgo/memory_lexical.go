package main

import (
	"context"

	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
	"github.com/kunalavghade/MemGo/internal/storage/memory"
)

type memoryLexicalAdapter struct {
	store *memory.Store
}

func (a *memoryLexicalAdapter) Name() string {
	return a.store.Name()
}

func (a *memoryLexicalAdapter) Capabilities() storage.Capabilities {
	return a.store.Capabilities()
}

func (a *memoryLexicalAdapter) UpsertBatch(ctx context.Context, tenantID string, docs []models.LexicalDoc) error {
	return a.store.UpsertLexicalBatch(ctx, tenantID, docs)
}

func (a *memoryLexicalAdapter) DeleteBatch(ctx context.Context, tenantID string, memoryIDs []string) error {
	return a.store.DeleteLexicalBatch(ctx, tenantID, memoryIDs)
}

func (a *memoryLexicalAdapter) Search(ctx context.Context, tenantID string, query storage.LexicalQuery) ([]models.ScoredHit, error) {
	return a.store.SearchLexical(ctx, tenantID, query)
}

func (a *memoryLexicalAdapter) Close() error {
	return a.store.Close()
}
