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
			Score: 0.5,
		},
		{
			Memory: models.Memory{
				ID:         "rank1-older",
				Importance: 0.5,
				Confidence: 0.8,
				UpdatedAt:  now.Add(-30 * 24 * time.Hour),
			},
			Score: 0.7,
		},
	}
	got := ApplyRankingSignals(items, now, DefaultRankingWeights())
	if got[0].Memory.ID != "rank1-older" {
		t.Fatalf("got top item %q want rank1-older (scores: %v vs %v)", got[0].Memory.ID, got[0].Score, got[1].Score)
	}
}

func TestFuseHitsPrefersAgreementBetweenSources(t *testing.T) {
	vectorHits := []models.ScoredHit{{MemoryID: "a", Score: 0.80}, {MemoryID: "both", Score: 0.78}, {MemoryID: "c", Score: 0.60}}
	lexicalHits := []models.ScoredHit{{MemoryID: "d", Score: 9}, {MemoryID: "both", Score: 8}}
	top := fuseHits(vectorHits, lexicalHits).top(1)
	if top[0].MemoryID != "both" {
		t.Fatalf("got %q want both", top[0].MemoryID)
	}
}

func TestFuseHitsHandlesSingleHit(t *testing.T) {
	top := fuseHits([]models.ScoredHit{{MemoryID: "only", Score: -0.2}}, nil).top(5)
	if len(top) != 1 || top[0].Score != vectorWeight {
		t.Fatalf("unexpected fusion of a single hit: %+v", top)
	}
}

func TestBoostNeighborsLiftsTurnNextToStrongMatch(t *testing.T) {
	fused := candidateSet{"question": {score: 0.9}, "unrelated": {score: 0.2}}
	boostNeighbors(fused, fused.top(2), []models.Edge{{MemoryID: "question", RelatedMemoryID: "answer"}})
	top := fused.top(2)
	if top[0].MemoryID != "question" || top[1].MemoryID != "answer" {
		t.Fatalf("unexpected order %+v", top)
	}
}

func TestApplyRankingSignalsUsesFeedback(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	items := []models.RankedMemory{
		{Memory: models.Memory{ID: "disliked", UpdatedAt: now, FeedbackScore: -0.8}, Score: 0.50},
		{Memory: models.Memory{ID: "liked", UpdatedAt: now, FeedbackScore: 0.8}, Score: 0.45},
	}
	if got := ApplyRankingSignals(items, now, DefaultRankingWeights()); got[0].Memory.ID != "liked" {
		t.Fatalf("got %q first want liked", got[0].Memory.ID)
	}
}

func TestFrequencyScoreFadesWithoutAccess(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	longAgo := now.Add(-4 * defaultHalfLifeHours * time.Hour)
	fresh := frequencyScore(models.Memory{AccessCount: 50, LastAccessedAt: &now}, now, defaultHalfLifeHours)
	stale := frequencyScore(models.Memory{AccessCount: 50, LastAccessedAt: &longAgo}, now, defaultHalfLifeHours)
	if stale >= fresh/10 {
		t.Fatalf("got stale %v fresh %v, want decay over four half-lives", stale, fresh)
	}
}
