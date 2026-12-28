package llm

import (
	"container/list"
	"context"
	"sync"
)

type cacheEntry struct {
	key string
	vec []float32
}

type CachedEmbedder struct {
	inner   Embedder
	maxSize int

	mu    sync.Mutex
	order *list.List
	items map[string]*list.Element
}

func NewCachedEmbedder(inner Embedder, maxSize int) Embedder {
	if inner == nil || maxSize <= 0 {
		return inner
	}
	return &CachedEmbedder{
		inner:   inner,
		maxSize: maxSize,
		order:   list.New(),
		items:   make(map[string]*list.Element, maxSize),
	}
}

func (c *CachedEmbedder) ModelID() string {
	return c.inner.ModelID()
}

func (c *CachedEmbedder) Dimensions() int {
	return c.inner.Dimensions()
}

func (c *CachedEmbedder) Close() error {
	return c.inner.Close()
}

func (c *CachedEmbedder) EmbedBatch(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return [][]float32{}, nil
	}
	results := make([][]float32, len(texts))
	var missIdx []int
	var missTexts []string

	c.mu.Lock()
	for i, text := range texts {
		if elem, ok := c.items[text]; ok {
			c.order.MoveToFront(elem)
			results[i] = cloneVector(elem.Value.(*cacheEntry).vec)
			continue
		}
		missIdx = append(missIdx, i)
		missTexts = append(missTexts, text)
	}
	c.mu.Unlock()

	if len(missTexts) == 0 {
		return results, nil
	}

	embedded, err := c.inner.EmbedBatch(ctx, missTexts)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	for pos, idx := range missIdx {
		if pos >= len(embedded) {
			break
		}
		vec := embedded[pos]
		results[idx] = cloneVector(vec)
		key := texts[idx]
		if elem, ok := c.items[key]; ok {
			elem.Value.(*cacheEntry).vec = cloneVector(vec)
			c.order.MoveToFront(elem)
			continue
		}
		elem := c.order.PushFront(&cacheEntry{key: key, vec: cloneVector(vec)})
		c.items[key] = elem
		for c.order.Len() > c.maxSize {
			oldest := c.order.Back()
			if oldest == nil {
				break
			}
			c.order.Remove(oldest)
			delete(c.items, oldest.Value.(*cacheEntry).key)
		}
	}
	c.mu.Unlock()

	return results, nil
}

func cloneVector(src []float32) []float32 {
	if len(src) == 0 {
		return nil
	}
	dst := make([]float32, len(src))
	copy(dst, src)
	return dst
}
