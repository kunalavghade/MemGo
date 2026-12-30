package worker

import (
	"context"
	"fmt"
	"math"
	"strings"

	"github.com/kunalavghade/MemGo/internal/models"
)

func (p *Projector) embedMemory(ctx context.Context, memory models.Memory) ([]float32, error) {
	texts := []string{memory.Content}
	conversation, err := p.withEarlierTurns(ctx, memory)
	if err != nil {
		return nil, err
	}
	if conversation != "" {
		texts = append(texts, conversation)
	}

	vectors, err := p.deps.Embedder.EmbedBatch(ctx, texts)
	if err != nil {
		return nil, fmt.Errorf("embedding memory %s: %w", memory.ID, err)
	}
	if len(vectors) != len(texts) {
		return nil, fmt.Errorf("embedder returned %d vectors for %d texts of memory %s", len(vectors), len(texts), memory.ID)
	}
	for _, vector := range vectors {
		if len(vector) == 0 || len(vector) != len(vectors[0]) {
			return nil, fmt.Errorf("embedder returned invalid vector for memory %s", memory.ID)
		}
	}
	if len(vectors) == 1 {
		return vectors[0], nil
	}
	return averageDirection(vectors), nil
}

func (p *Projector) withEarlierTurns(ctx context.Context, memory models.Memory) (string, error) {
	if p.deps.Sessions == nil || p.deps.ContextTurns <= 0 || memory.SessionID == "" {
		return "", nil
	}
	earlier, err := p.deps.Sessions.PreviousInSession(ctx, memory, p.deps.ContextTurns)
	if err != nil {
		return "", fmt.Errorf("loading session context for memory %s: %w", memory.ID, err)
	}
	if len(earlier) == 0 {
		return "", nil
	}
	turns := make([]string, 0, len(earlier)+1)
	for _, turn := range earlier {
		turns = append(turns, turn.Content)
	}
	return strings.Join(append(turns, memory.Content), "\n"), nil
}

func averageDirection(vectors [][]float32) []float32 {
	sum := make([]float64, len(vectors[0]))
	for _, vector := range vectors {
		length := vectorLength(vector)
		if length == 0 {
			continue
		}
		for i, value := range vector {
			sum[i] += float64(value) / length
		}
	}
	var squared float64
	for _, value := range sum {
		squared += value * value
	}
	total := math.Sqrt(squared)
	average := make([]float32, len(sum))
	if total == 0 {
		return average
	}
	for i, value := range sum {
		average[i] = float32(value / total)
	}
	return average
}

func vectorLength(vector []float32) float64 {
	var squared float64
	for _, value := range vector {
		squared += float64(value) * float64(value)
	}
	return math.Sqrt(squared)
}
