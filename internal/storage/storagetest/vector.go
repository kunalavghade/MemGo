package storagetest

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
)

const (
	contractTimeout = 90 * time.Second
	scoreTolerance  = 0.02
	dimensions      = 3
)

var runs atomic.Int64

var (
	pointingX    = []float32{1, 0, 0}
	leaningX     = []float32{0.8, 0.6, 0}
	pointingY    = []float32{0, 1, 0}
	nearestFirst = [][]float32{pointingX, leaningX, pointingY}
)

func RunVectorStore(t *testing.T, open func(t *testing.T) storage.VectorStore) {
	t.Helper()
	cases := map[string]func(*vectorCase){
		"filters by metadata":             testMetadataFilter,
		"accepts nested and null values":  testNestedMetadata,
		"replaces an updated memory":      testReplace,
		"keeps tenants apart":             testTenants,
		"deletes only what was asked":     testDelete,
		"deletes from an empty index":     testDeleteFromEmptyIndex,
		"writes more than one full batch": testLargeBatch,
	}
	for _, metric := range open(t).Capabilities().DistanceMetrics {
		cases["ranks by "+string(metric)] = func(c *vectorCase) { testRanking(c, metric) }
	}
	for name, run := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run(newVectorCase(t, open(t)))
		})
	}
}

type vectorCase struct {
	*testing.T
	ctx   context.Context
	store storage.VectorStore
	run   int64
	spec  storage.IndexSpec
}

func newVectorCase(t *testing.T, store storage.VectorStore) *vectorCase {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), contractTimeout)
	t.Cleanup(func() {
		cancel()
		_ = store.Close()
	})
	run := time.Now().UnixNano() + runs.Add(1)
	return &vectorCase{T: t, ctx: ctx, store: store, run: run, spec: storage.IndexSpec{
		Profile:    fmt.Sprintf("contract-%d", run),
		TenantID:   "tenant-a",
		ModelID:    "contract",
		Dimensions: dimensions,
		Metric:     storage.MetricCosine,
		Isolation:  storage.IsolationSharedFilter,
	}}
}

func (c *vectorCase) id(number int) string {
	return fmt.Sprintf("%08x-0000-4000-8000-%012x", uint32(c.run), number)
}

func (c *vectorCase) record(number int, embedding []float32, metadata map[string]any) storage.VectorRecord {
	return storage.VectorRecord{
		MemoryID:   c.id(number),
		TenantID:   c.spec.TenantID,
		MemoryType: models.MemoryTypeSemantic,
		Version:    1,
		Embedding:  embedding,
		Metadata:   metadata,
	}
}

func (c *vectorCase) write(spec storage.IndexSpec, records ...storage.VectorRecord) {
	c.Helper()
	if err := c.store.UpsertBatch(c.ctx, spec, records); err != nil {
		c.Fatalf("upsert: %v", err)
	}
}

func (c *vectorCase) search(spec storage.IndexSpec, filter map[string]any) []models.ScoredHit {
	c.Helper()
	hits, err := c.store.Search(c.ctx, spec, storage.VectorQuery{
		Embedding: pointingX,
		Limit:     10,
		Scope:     models.SearchScope{Metadata: filter},
	})
	if err != nil {
		c.Fatalf("search with filter %v: %v", filter, err)
	}
	return hits
}

func (c *vectorCase) wantFound(hits []models.ScoredHit, numbers ...int) {
	c.Helper()
	got := make([]string, len(hits))
	for i, hit := range hits {
		got[i] = hit.MemoryID
	}
	want := make([]string, len(numbers))
	for i, number := range numbers {
		want[i] = c.id(number)
	}
	if !slices.Equal(got, want) {
		c.Fatalf("got memories %v want %v", got, want)
	}
}

func testRanking(c *vectorCase, metric storage.DistanceMetric) {
	c.spec.Metric = metric
	records := make([]storage.VectorRecord, len(nearestFirst))
	for i, embedding := range nearestFirst {
		records[i] = c.record(i, embedding, nil)
	}
	slices.Reverse(records)
	c.write(c.spec, records...)

	hits := c.search(c.spec, nil)
	c.wantFound(hits, 0, 1, 2)
	if hits[0].Score <= hits[1].Score || hits[1].Score <= hits[2].Score {
		c.Fatalf("a closer memory must score higher, got %+v", hits)
	}
	if metric != storage.MetricCosine {
		return
	}
	for i, want := range []float64{1, 0.8, 0} {
		if math.Abs(hits[i].Score-want) > scoreTolerance {
			c.Errorf("cosine score of memory %d: got %.3f want %.1f", i, hits[i].Score, want)
		}
	}
}

func testMetadataFilter(c *vectorCase) {
	if !c.store.Capabilities().SupportsNativeFilter {
		c.Skip("this store does not filter by metadata")
	}
	c.write(c.spec,
		c.record(0, pointingX, map[string]any{"topic": `tea "green"`, "pinned": false, "level": float64(1), "ratio": 0.5}),
		c.record(1, leaningX, map[string]any{"topic": "coffee", "pinned": true, "level": float64(2), "ratio": 1.5}),
	)
	for _, filter := range []map[string]any{
		{"topic": "coffee"},
		{"pinned": true},
		{"level": float64(2)},
		{"ratio": 1.5},
		{"topic": "coffee", "pinned": true},
	} {
		c.wantFound(c.search(c.spec, filter), 1)
	}
	c.wantFound(c.search(c.spec, map[string]any{"topic": `tea "green"`}), 0)
	c.wantFound(c.search(c.spec, map[string]any{"topic": "water"}))
}

func testNestedMetadata(c *vectorCase) {
	c.write(c.spec, c.record(0, pointingX, map[string]any{
		"topic":  "tea",
		"source": map[string]any{"channel": "chat"},
		"tags":   []any{"a", 1, true},
		"empty":  []any{},
		"note":   nil,
	}))
	c.wantFound(c.search(c.spec, nil), 0)
}

func testReplace(c *vectorCase) {
	c.write(c.spec, c.record(0, pointingX, nil), c.record(1, leaningX, nil))
	c.write(c.spec, c.record(0, pointingY, nil))
	c.wantFound(c.search(c.spec, nil), 1, 0)
}

func testTenants(c *vectorCase) {
	for _, isolation := range c.store.Capabilities().IsolationModes {
		mine := c.spec
		mine.Isolation = isolation
		other := mine
		other.TenantID = "tenant-b"
		c.write(mine, c.record(0, pointingX, nil))
		c.wantFound(c.search(mine, nil), 0)
		c.wantFound(c.search(other, nil))
		if c.store.Capabilities().SupportsNativeFilter {
			c.wantFound(c.search(other, map[string]any{"tenant_id": mine.TenantID}))
		}
	}
}

func testDelete(c *vectorCase) {
	c.write(c.spec, c.record(0, pointingX, nil), c.record(1, leaningX, nil))
	for range 2 {
		if err := c.store.DeleteBatch(c.ctx, c.spec, []string{c.id(0)}); err != nil {
			c.Fatalf("delete: %v", err)
		}
	}
	c.wantFound(c.search(c.spec, nil), 1)
}

func testDeleteFromEmptyIndex(c *vectorCase) {
	if err := c.store.DeleteBatch(c.ctx, c.spec, []string{c.id(0)}); err != nil {
		c.Fatalf("delete before the first write: %v", err)
	}
}

func testLargeBatch(c *vectorCase) {
	total := c.store.Capabilities().MaxBatchSize + 1
	records := make([]storage.VectorRecord, total)
	for i := range records {
		records[i] = c.record(i, pointingY, nil)
	}
	records[total-1].Embedding = pointingX
	c.write(c.spec, records...)
	if hits := c.search(c.spec, nil); len(hits) == 0 || hits[0].MemoryID != c.id(total-1) {
		c.Fatalf("the last of %d memories was not found first: %+v", total, hits)
	}
}
