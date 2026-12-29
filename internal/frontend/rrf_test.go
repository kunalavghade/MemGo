package frontend

import (
	"math"
	"testing"
	"time"

	"github.com/kunalavghade/MemGo/internal/models"
)

func TestApplyRankingSignals(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	items := []models.RankedMemory{
		{
			Memory: models.Memory{
				ID:         "old-low",
				Importance: 0.1,
				Confidence: 0.2,
				UpdatedAt:  now.Add(-30 * 24 * time.Hour),
			},
			Score: 0.02,
		},
		{
			Memory: models.Memory{
				ID:         "new-high",
				Importance: 1.5,
				Confidence: 0.9,
				UpdatedAt:  now.Add(-1 * time.Hour),
			},
			Score: 0.02,
		},
		{
			Memory: models.Memory{
				ID:         "mid",
				Importance: -0.5,
				Confidence: 0.5,
				UpdatedAt:  now.Add(-7 * 24 * time.Hour),
			},
			Score: 0.02,
		},
	}

	got := ApplyRankingSignals(items, now, DefaultRankingWeights())
	if got[0].Memory.ID != "new-high" {
		t.Fatalf("got top item %q want new-high", got[0].Memory.ID)
	}
	if got[1].Memory.ID != "mid" {
		t.Fatalf("got second item %q want mid", got[1].Memory.ID)
	}
	if got[2].Memory.ID != "old-low" {
		t.Fatalf("got third item %q want old-low", got[2].Memory.ID)
	}
}

func TestRecencyDecayHalfLife(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	got := recencyDecay(now.Add(-168*time.Hour), now, 168)
	if math.Abs(got-0.5) > 1e-9 {
		t.Fatalf("got half-life decay %v want 0.5", got)
	}
	if got := recencyDecay(now.Add(time.Hour), now, 168); got != 1.0 {
		t.Fatalf("future timestamp should clamp to 1.0, got %v", got)
	}
	if got := recencyDecay(time.Time{}, now, 168); got != 0 {
		t.Fatalf("zero updated_at should return 0, got %v", got)
	}
}

func TestFrequencyScoreBoostsRanking(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	items := []models.RankedMemory{
		{Memory: models.Memory{ID: "cold", UpdatedAt: now, AccessCount: 0}, Score: 0.02},
		{Memory: models.Memory{ID: "hot", UpdatedAt: now, AccessCount: 80}, Score: 0.02},
	}
	got := ApplyRankingSignals(items, now, DefaultRankingWeights())
	if got[0].Memory.ID != "hot" || got[0].Score <= got[1].Score {
		t.Fatalf("expected frequently accessed item first, got %+v", got)
	}
}

func TestApplyRankingSignalsPreservesRelevanceOrder(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	items := []models.RankedMemory{
		{
			Memory: models.Memory{
				ID:         "rank10-newer",
				Importance: 1.0,
				Confidence: 1.0,
				UpdatedAt:  now,
			},
			Score: 1.0 / (60.0 + 10.0),
		},
		{
			Memory: models.Memory{
				ID:         "rank1-older",
				Importance: 0.5,
				Confidence: 0.8,
				UpdatedAt:  now.Add(-30 * 24 * time.Hour),
			},
			Score: 1.0 / (60.0 + 1.0),
		},
	}
	got := ApplyRankingSignals(items, now, DefaultRankingWeights())
	if got[0].Memory.ID != "rank1-older" {
		t.Fatalf("got top item %q want rank1-older (scores: %v vs %v)", got[0].Memory.ID, got[0].Score, got[1].Score)
	}
}

func TestBoostQueryCoveragePromotesDirectEntityMatch(t *testing.T) {
	items := []models.RankedMemory{
		{
			Memory: models.Memory{ID: "neighbor", Content: "Caroline went to the park on Sunday."},
			Score:  0.0164,
		},
		{
			Memory: models.Memory{ID: "gold", Content: "Caroline went to the LGBTQ support group on 7 May 2023."},
			Score:  0.0156,
		},
	}
	got := BoostQueryCoverage("When did Caroline go to the LGBTQ support group?", items)
	if got[0].Memory.ID != "gold" {
		t.Fatalf("got top item %q want gold (scores: %v vs %v)", got[0].Memory.ID, got[0].Score, got[1].Score)
	}
}

func TestFuseRRFWeightedKeepsPrimaryRankAheadOfGraphExpansion(t *testing.T) {
	vec := []models.ScoredHit{
		{MemoryID: "gold", Score: 0.9, Source: "vector"},
		{MemoryID: "neighbor", Score: 0.8, Source: "vector"},
	}
	lex := []models.ScoredHit{
		{MemoryID: "gold", Score: 0.7, Source: "lexical"},
	}
	graph := []models.ScoredHit{
		{MemoryID: "neighbor", Score: 1.0, Source: "graph"},
		{MemoryID: "hop2", Score: 0.5, Source: "graph"},
	}
	fused := FuseRRFWeighted([][]models.ScoredHit{vec, lex, graph}, []float64{1.0, 1.0, 0.9}, 60, 3)
	if len(fused) != 3 || fused[0].MemoryID != "gold" {
		t.Fatalf("expected dual-source primary gold to stay #1 ahead of graph-boosted neighbor, got %+v", fused)
	}
}
