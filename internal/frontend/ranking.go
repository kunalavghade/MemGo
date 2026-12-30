package frontend

import (
	"cmp"
	"math"
	"slices"
	"time"

	"github.com/kunalavghade/MemGo/internal/models"
)

const (
	defaultHalfLifeHours = 168.0
	accessSaturation     = 100.0
	vectorWeight         = 0.5
	lexicalWeight        = 0.5
	neighborWeight       = 0.3
	graphWeight          = 0.4
)

type RankingWeights struct {
	Importance    float64
	Confidence    float64
	Recency       float64
	Frequency     float64
	Feedback      float64
	HalfLifeHours float64
}

func DefaultRankingWeights() RankingWeights {
	return RankingWeights{
		Importance:    0.03,
		Confidence:    0.02,
		Recency:       0.02,
		Frequency:     0.01,
		Feedback:      0.1,
		HalfLifeHours: defaultHalfLifeHours,
	}
}

type candidate struct {
	score  float64
	source string
}

type candidateSet map[string]candidate

func (c candidateSet) add(memoryID string, score float64, source string) {
	entry, ok := c[memoryID]
	if !ok {
		entry.source = source
	}
	entry.score += score
	c[memoryID] = entry
}

func (c candidateSet) top(limit int) []models.ScoredHit {
	hits := make([]models.ScoredHit, 0, len(c))
	for id, entry := range c {
		hits = append(hits, models.ScoredHit{MemoryID: id, Score: entry.score, Source: entry.source})
	}
	slices.SortFunc(hits, func(a, b models.ScoredHit) int {
		return cmp.Or(cmp.Compare(b.Score, a.Score), cmp.Compare(a.MemoryID, b.MemoryID))
	})
	return hits[:min(limit, len(hits))]
}

func fuseHits(vectorHits []models.ScoredHit, lexicalHits []models.ScoredHit) candidateSet {
	fused := make(candidateSet, len(vectorHits)+len(lexicalHits))
	addNormalized(fused, vectorHits, lowestScore(vectorHits), vectorWeight)
	addNormalized(fused, lexicalHits, 0, lexicalWeight)
	return fused
}

func addNormalized(fused candidateSet, hits []models.ScoredHit, floor float64, weight float64) {
	spread := highestScore(hits) - floor
	for _, hit := range hits {
		normalized := 1.0
		if spread > 0 {
			normalized = (hit.Score - floor) / spread
		}
		fused.add(hit.MemoryID, weight*normalized, hit.Source)
	}
}

func lowestScore(hits []models.ScoredHit) float64 {
	lowest := math.Inf(1)
	for _, hit := range hits {
		lowest = min(lowest, hit.Score)
	}
	return lowest
}

func highestScore(hits []models.ScoredHit) float64 {
	highest := math.Inf(-1)
	for _, hit := range hits {
		highest = max(highest, hit.Score)
	}
	return highest
}

func boostNeighbors(fused candidateSet, seeds []models.ScoredHit, neighbors []models.Edge) {
	seedScores := make(map[string]float64, len(seeds))
	for _, seed := range seeds {
		seedScores[seed.MemoryID] = seed.Score
	}
	bestNearby := make(map[string]float64, len(neighbors))
	for _, edge := range neighbors {
		bestNearby[edge.RelatedMemoryID] = max(bestNearby[edge.RelatedMemoryID], seedScores[edge.MemoryID])
	}
	for id, nearby := range bestNearby {
		fused.add(id, neighborWeight*nearby, "session")
	}
}

func addGraphHits(fused candidateSet, seeds []models.ScoredHit, graphHits []models.ScoredHit) {
	for _, hit := range graphHits {
		if _, known := fused[hit.MemoryID]; known {
			continue
		}
		fused.add(hit.MemoryID, graphWeight*hit.Score*seeds[0].Score, hit.Source)
	}
}

func ApplyRankingSignals(items []models.RankedMemory, now time.Time, weights RankingWeights) []models.RankedMemory {
	halfLife := weights.HalfLifeHours
	if halfLife <= 0 {
		halfLife = defaultHalfLifeHours
	}
	ranked := slices.Clone(items)
	for i := range ranked {
		memory := ranked[i].Memory
		ranked[i].Score += weights.Importance*clampScore(memory.Importance) +
			weights.Confidence*clampScore(memory.Confidence) +
			weights.Recency*recencyDecay(memory.UpdatedAt, now, halfLife) +
			weights.Frequency*frequencyScore(memory, now, halfLife) +
			weights.Feedback*max(-1, min(1, memory.FeedbackScore))
	}
	slices.SortFunc(ranked, func(a, b models.RankedMemory) int {
		return cmp.Or(cmp.Compare(b.Score, a.Score), cmp.Compare(a.Memory.ID, b.Memory.ID))
	})
	return ranked
}

func recencyDecay(updatedAt time.Time, now time.Time, halfLifeHours float64) float64 {
	if updatedAt.IsZero() || now.IsZero() {
		return 0
	}
	ageHours := now.Sub(updatedAt).Hours()
	if ageHours <= 0 {
		return 1.0
	}
	return math.Pow(0.5, ageHours/halfLifeHours)
}

func clampScore(v float64) float64 {
	return max(0, min(1, v))
}

func frequencyScore(memory models.Memory, now time.Time, halfLifeHours float64) float64 {
	if memory.AccessCount <= 0 {
		return 0
	}
	frequency := min(1, math.Log1p(float64(memory.AccessCount))/math.Log1p(accessSaturation))
	if memory.LastAccessedAt == nil {
		return frequency
	}
	return frequency * recencyDecay(*memory.LastAccessedAt, now, halfLifeHours)
}
