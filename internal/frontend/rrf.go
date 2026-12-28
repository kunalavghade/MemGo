package frontend

import (
	"math"
	"slices"
	"time"

	"github.com/kunalavghade/MemGo/internal/models"
)

const (
	defaultRRFConstant   = 60.0
	defaultHalfLifeHours = 168.0
)

type RankingWeights struct {
	RRF           float64
	Importance    float64
	Confidence    float64
	Recency       float64
	Frequency     float64
	HalfLifeHours float64
}

func DefaultRankingWeights() RankingWeights {
	return RankingWeights{
		RRF:           1.0,
		Importance:    0.0015,
		Confidence:    0.001,
		Recency:       0.001,
		Frequency:     0.0005,
		HalfLifeHours: defaultHalfLifeHours,
	}
}

func ApplyRankingSignals(items []models.RankedMemory, now time.Time, weights RankingWeights) []models.RankedMemory {
	if len(items) == 0 {
		return items
	}
	halfLife := weights.HalfLifeHours
	if halfLife <= 0 {
		halfLife = defaultHalfLifeHours
	}

	ranked := make([]models.RankedMemory, len(items))
	copy(ranked, items)

	for i := range ranked {
		item := &ranked[i]
		imp := clampScore(item.Memory.Importance)
		conf := clampScore(item.Memory.Confidence)
		recency := recencyDecay(item.Memory.UpdatedAt, now, halfLife)
		freq := frequencyScore(item.Memory.AccessCount)
		item.Score = weights.RRF*item.Score + weights.Importance*imp + weights.Confidence*conf + weights.Recency*recency + weights.Frequency*freq
	}

	slices.SortFunc(ranked, func(a, b models.RankedMemory) int {
		if a.Score > b.Score {
			return -1
		}
		if a.Score < b.Score {
			return 1
		}
		if a.Memory.ID < b.Memory.ID {
			return -1
		}
		if a.Memory.ID > b.Memory.ID {
			return 1
		}
		return 0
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
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func frequencyScore(accessCount int64) float64 {
	if accessCount <= 0 {
		return 0
	}
	score := math.Log1p(float64(accessCount)) / math.Log1p(100.0)
	if score > 1 {
		return 1
	}
	return score
}

func FuseRRF(resultSets [][]models.ScoredHit, k float64, limit int) []models.ScoredHit {
	if k <= 0 {
		k = defaultRRFConstant
	}

	type accumulator struct {
		score  float64
		source string
	}
	total := 0
	for _, hits := range resultSets {
		total += len(hits)
	}
	byID := make(map[string]accumulator, total)

	for _, hits := range resultSets {
		for rank, hit := range hits {
			entry, ok := byID[hit.MemoryID]
			if !ok {
				entry.source = hit.Source
			}
			entry.score += 1.0 / (k + float64(rank+1))
			byID[hit.MemoryID] = entry
		}
	}

	fused := make([]models.ScoredHit, 0, len(byID))
	for id, entry := range byID {
		fused = append(fused, models.ScoredHit{
			MemoryID: id,
			Score:    entry.score,
			Source:   entry.source,
		})
	}

	slices.SortFunc(fused, func(a, b models.ScoredHit) int {
		if a.Score > b.Score {
			return -1
		}
		if a.Score < b.Score {
			return 1
		}
		if a.MemoryID < b.MemoryID {
			return -1
		}
		if a.MemoryID > b.MemoryID {
			return 1
		}
		return 0
	})

	if limit > 0 && len(fused) > limit {
		fused = fused[:limit]
	}
	return fused
}
