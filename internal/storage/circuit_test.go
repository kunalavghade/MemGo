package storage

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kunalavghade/MemGo/internal/models"
)

type toggleVectorStore struct {
	err   error
	calls int
}

func (s *toggleVectorStore) Name() string                                                 { return "toggle" }
func (s *toggleVectorStore) Capabilities() Capabilities                                   { return Capabilities{} }
func (s *toggleVectorStore) EnsureIndex(context.Context, IndexSpec) error                 { return nil }
func (s *toggleVectorStore) UpsertBatch(context.Context, IndexSpec, []VectorRecord) error { return nil }
func (s *toggleVectorStore) DeleteBatch(context.Context, IndexSpec, []string) error       { return nil }
func (s *toggleVectorStore) Close() error                                                 { return nil }
func (s *toggleVectorStore) Search(context.Context, IndexSpec, VectorQuery) ([]models.ScoredHit, error) {
	s.calls++
	return nil, s.err
}

func TestCircuitVectorStoreOpenHalfOpenClose(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	inner := &toggleVectorStore{err: errors.New("backend down")}
	wrapped := NewCircuitVectorStore(inner, 2, 10*time.Second)
	wrapped.breaker.now = func() time.Time { return now }

	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if _, err := wrapped.Search(ctx, IndexSpec{}, VectorQuery{}); err == nil {
			t.Fatalf("expected backend error")
		}
	}
	if _, err := wrapped.Search(ctx, IndexSpec{}, VectorQuery{}); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("got err %v want ErrCircuitOpen", err)
	}
	if inner.calls != 2 {
		t.Fatalf("circuit should short-circuit calls, got %d want 2", inner.calls)
	}

	now = now.Add(11 * time.Second)
	inner.err = nil
	if _, err := wrapped.Search(ctx, IndexSpec{}, VectorQuery{}); err != nil {
		t.Fatalf("expected half-open probe to succeed, got %v", err)
	}
	if _, err := wrapped.Search(ctx, IndexSpec{}, VectorQuery{}); err != nil {
		t.Fatalf("expected closed circuit to allow subsequent calls, got %v", err)
	}
	if inner.calls != 4 {
		t.Fatalf("got %d inner calls want 4", inner.calls)
	}
}
