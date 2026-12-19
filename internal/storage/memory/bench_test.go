package memory

import (
	"context"
	"fmt"
	"testing"

	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
)

func makeVec(dims int, seed int) []float32 {
	vec := make([]float32, dims)
	for i := range vec {
		vec[i] = float32((i+seed)%13+1) * 0.05
	}
	return vec
}

func BenchmarkCosineSimilarity384(b *testing.B) {
	a := makeVec(384, 1)
	c := makeVec(384, 5)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = cosineSimilarity(a, c)
	}
}

func BenchmarkCosineSimilarity1536(b *testing.B) {
	a := makeVec(1536, 1)
	c := makeVec(1536, 5)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = cosineSimilarity(a, c)
	}
}

func BenchmarkVectorSearch1000x384(b *testing.B) {
	store := NewStore()
	ctx := context.Background()
	spec := storage.IndexSpec{TenantID: "t-bench"}
	records := make([]storage.VectorRecord, 1000)
	for i := range records {
		records[i] = storage.VectorRecord{
			MemoryID:   fmt.Sprintf("mem-%d", i),
			TenantID:   "t-bench",
			MemoryType: models.MemoryTypeSemantic,
			Version:    1,
			Embedding:  makeVec(384, i),
		}
	}
	_ = store.UpsertBatch(ctx, spec, records)
	query := storage.VectorQuery{Embedding: makeVec(384, 42), Limit: 10}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := store.Search(ctx, spec, query)
		if err != nil {
			b.Fatalf("search: %v", err)
		}
	}
}
