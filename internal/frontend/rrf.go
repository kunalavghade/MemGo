package frontend

import (
	"math"
	"slices"
	"strings"
	"time"
	"unicode"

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
	return FuseRRFWeighted(resultSets, nil, k, limit)
}

func FuseRRFWeighted(resultSets [][]models.ScoredHit, weights []float64, k float64, limit int) []models.ScoredHit {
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

	for i, hits := range resultSets {
		w := 1.0
		if i < len(weights) && weights[i] > 0 {
			w = weights[i]
		}
		for rank, hit := range hits {
			entry, ok := byID[hit.MemoryID]
			if !ok {
				entry.source = hit.Source
			}
			entry.score += w / (k + float64(rank+1))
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

var queryStopwords = map[string]struct{}{
	"what": {}, "when": {}, "where": {}, "which": {}, "who": {}, "whom": {}, "whose": {}, "why": {}, "how": {},
	"is": {}, "are": {}, "was": {}, "were": {}, "be": {}, "been": {}, "being": {},
	"do": {}, "does": {}, "did": {}, "has": {}, "have": {}, "had": {},
	"the": {}, "a": {}, "an": {}, "and": {}, "or": {}, "of": {}, "in": {}, "on": {}, "at": {}, "to": {}, "for": {}, "from": {}, "with": {}, "by": {}, "about": {}, "into": {},
	"that": {}, "this": {}, "these": {}, "those": {}, "it": {}, "its": {}, "they": {}, "them": {}, "their": {},
	"she": {}, "her": {}, "hers": {}, "he": {}, "him": {}, "his": {}, "my": {}, "mine": {}, "you": {}, "your": {},
	"can": {}, "could": {}, "would": {}, "should": {}, "will": {}, "many": {}, "much": {}, "long": {},
}

func tokenizeContentTerms(text string) []string {
	raw := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	terms := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, tok := range raw {
		if len(tok) < 2 {
			continue
		}
		if _, stop := queryStopwords[tok]; stop {
			continue
		}
		if _, dup := seen[tok]; dup {
			continue
		}
		seen[tok] = struct{}{}
		terms = append(terms, tok)
	}
	return terms
}

func BoostQueryCoverage(query string, items []models.RankedMemory) []models.RankedMemory {
	terms := tokenizeContentTerms(query)
	if len(terms) == 0 || len(items) <= 1 {
		return items
	}
	var bigrams []string
	for i := 0; i+1 < len(terms); i++ {
		bigrams = append(bigrams, terms[i]+" "+terms[i+1])
	}

	boosted := make([]models.RankedMemory, len(items))
	copy(boosted, items)
	for i := range boosted {
		docTerms := tokenizeContentTerms(boosted[i].Memory.Content)
		docSet := make(map[string]struct{}, len(docTerms))
		for _, tok := range docTerms {
			docSet[tok] = struct{}{}
		}
		matched := 0
		for _, tok := range terms {
			if _, ok := docSet[tok]; ok {
				matched++
			}
		}
		coverage := float64(matched) / float64(len(terms))
		phraseMatch := 0.0
		if len(bigrams) > 0 {
			normDoc := strings.Join(docTerms, " ")
			for _, bg := range bigrams {
				if strings.Contains(normDoc, bg) {
					phraseMatch = 1.0
					break
				}
			}
		}
		boosted[i].Score += 0.0025*coverage + 0.0015*phraseMatch
	}

	slices.SortFunc(boosted, func(a, b models.RankedMemory) int {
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
	return boosted
}
