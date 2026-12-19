package frontend

import (
	"slices"

	"github.com/kunalavghade/MemGo/internal/models"
)

const defaultRRFConstant = 60.0

func FuseRRF(resultSets [][]models.ScoredHit, k float64, limit int) []models.ScoredHit {
	if k <= 0 {
		k = defaultRRFConstant
	}

	type accumulator struct {
		score  float64
		source string
	}
	byID := make(map[string]*accumulator)

	for _, hits := range resultSets {
		for rank, hit := range hits {
			entry, ok := byID[hit.MemoryID]
			if !ok {
				entry = &accumulator{source: hit.Source}
				byID[hit.MemoryID] = entry
			}
			entry.score += 1.0 / (k + float64(rank+1))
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
