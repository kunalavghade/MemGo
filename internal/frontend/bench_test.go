package frontend_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/kunalavghade/MemGo/internal/frontend"
	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
	"github.com/kunalavghade/MemGo/internal/storage/memory"
)

func BenchmarkFuseRRF(b *testing.B) {
	sets := make([][]models.ScoredHit, 3)
	for s := range sets {
		hits := make([]models.ScoredHit, 50)
		for i := range hits {
			hits[i] = models.ScoredHit{
				MemoryID: fmt.Sprintf("mem-%d", (i+s*7)%80),
				Score:    1.0 - float64(i)*0.01,
				Source:   fmt.Sprintf("src-%d", s),
			}
		}
		sets[s] = hits
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = frontend.FuseRRF(sets, 60, 10)
	}
}

func BenchmarkApplyRankingSignals(b *testing.B) {
	now := time.Now().UTC()
	items := make([]models.RankedMemory, 50)
	for i := range items {
		items[i] = models.RankedMemory{
			Memory: models.Memory{
				ID:         fmt.Sprintf("mem-%d", i),
				Importance: float64(i%10) / 10.0,
				Confidence: float64((i+3)%10) / 10.0,
				UpdatedAt:  now.Add(-time.Duration(i) * time.Hour),
			},
			Score: 0.03 - float64(i)*0.0002,
		}
	}
	weights := frontend.DefaultRankingWeights()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = frontend.ApplyRankingSignals(items, now, weights)
	}
}

func BenchmarkSearchHandler(b *testing.B) {
	store := memory.NewStore()
	ctx := context.Background()
	now := time.Now().UTC()
	for i := 0; i < 200; i++ {
		id := fmt.Sprintf("mem-%d", i)
		mem := models.Memory{
			ID:         id,
			TenantID:   "t-bench",
			MemoryType: models.MemoryTypeSemantic,
			Content:    "golang concurrent memory platform scheduler",
			Importance: 0.7,
			Confidence: 0.9,
			Version:    1,
			CreatedAt:  now,
			UpdatedAt:  now,
		}
		_, _ = store.Create(ctx, mem)
		_ = store.UpsertLexicalBatch(ctx, "t-bench", []models.LexicalDoc{{
			MemoryID:   id,
			TenantID:   "t-bench",
			MemoryType: mem.MemoryType,
			Version:    1,
			Content:    mem.Content,
		}})
		_ = store.UpsertBatch(ctx, storage.IndexSpec{TenantID: "t-bench"}, []storage.VectorRecord{{
			MemoryID:   id,
			TenantID:   "t-bench",
			MemoryType: mem.MemoryType,
			Version:    1,
			Embedding:  []float32{float32(i%7) + 0.1, 0.5, 0.2, 0.8},
		}})
	}

	srv := frontend.NewServer(frontend.Dependencies{
		Metadata: store,
		Vector:   store,
		Lexical:  lexicalAdapter{store: store},
		Graph:    store,
	})
	handler := srv.Handler()
	payload := []byte(`{"tenant_id":"t-bench","query":"golang scheduler","embedding":[0.5,0.5,0.2,0.8],"limit":10}`)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodPost, "/v1/memories/search", bytes.NewReader(payload))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("unexpected status %d", rec.Code)
		}
	}
}
