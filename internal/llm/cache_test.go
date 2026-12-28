package llm

import (
	"context"
	"testing"
)

type countingEmbedder struct {
	calls int
	texts []string
}

func (c *countingEmbedder) ModelID() string { return "stub" }
func (c *countingEmbedder) Dimensions() int { return 2 }
func (c *countingEmbedder) Close() error    { return nil }
func (c *countingEmbedder) EmbedBatch(_ context.Context, texts []string) ([][]float32, error) {
	c.calls++
	c.texts = append(c.texts, texts...)
	out := make([][]float32, len(texts))
	for i, text := range texts {
		out[i] = []float32{float32(len(text)), 1.0}
	}
	return out, nil
}

func TestCachedEmbedderHitsAndEvictsLRU(t *testing.T) {
	base := &countingEmbedder{}
	cached := NewCachedEmbedder(base, 2)
	ctx := context.Background()

	got, err := cached.EmbedBatch(ctx, []string{"alpha", "beta"})
	if err != nil || len(got) != 2 {
		t.Fatalf("first batch failed: got=%v err=%v", got, err)
	}
	if base.calls != 1 {
		t.Fatalf("got %d calls want 1", base.calls)
	}

	got, err = cached.EmbedBatch(ctx, []string{"alpha"})
	if err != nil || len(got) != 1 || got[0][0] != 5 {
		t.Fatalf("cache hit failed: got=%v err=%v", got, err)
	}
	if base.calls != 1 {
		t.Fatalf("expected cache hit without calling inner, got %d calls", base.calls)
	}

	if _, err := cached.EmbedBatch(ctx, []string{"gamma"}); err != nil {
		t.Fatalf("third batch failed: %v", err)
	}
	if base.calls != 2 {
		t.Fatalf("got %d calls want 2", base.calls)
	}

	if _, err := cached.EmbedBatch(ctx, []string{"alpha"}); err != nil {
		t.Fatalf("expected alpha retained after LRU hit: %v", err)
	}
	if base.calls != 2 {
		t.Fatalf("alpha should have been retained over beta, got %d calls", base.calls)
	}

	if _, err := cached.EmbedBatch(ctx, []string{"beta"}); err != nil {
		t.Fatalf("beta re-embed failed: %v", err)
	}
	if base.calls != 3 {
		t.Fatalf("beta should have been evicted, got %d calls", base.calls)
	}
}

func TestNewCachedEmbedderDisabledWhenZero(t *testing.T) {
	base := &countingEmbedder{}
	got := NewCachedEmbedder(base, 0)
	if got != base {
		t.Fatalf("expected original embedder when maxSize <= 0")
	}
}
