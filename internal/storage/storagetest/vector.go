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
	searchLimit     = 10
	crowdSize       = 150
)

var runs atomic.Int64

var (
	pointingX    = []float32{1, 0, 0}
	leaningX     = []float32{0.8, 0.6, 0}
	pointingY    = []float32{0, 1, 0}
	nearestFirst = [][]float32{pointingX, leaningX, pointingY}
)

type VectorDriver struct {
	Open             func(t *testing.T) storage.VectorStore
	WriteOlderVector func(ctx context.Context, store storage.VectorStore, spec storage.IndexSpec, record storage.VectorRecord) error
}

func RunVectorStore(t *testing.T, driver VectorDriver) {
	t.Helper()
	cases := map[string]func(*vectorCase){
		"filters by metadata":             testMetadataFilter,
		"filters by owner":                testOwnerFilter,
		"finds an owner in a large crowd": testOwnerInCrowd,
		"accepts nested and null values":  testNestedMetadata,
		"replaces an updated memory":      testReplace,
		"keeps tenants apart":             testTenants,
		"deletes only what was asked":     testDelete,
		"deletes from an empty index":     testDeleteFromEmptyIndex,
		"writes more than one full batch": testLargeBatch,
	}
	if driver.WriteOlderVector != nil {
		cases["finds vectors stored before owners were"] = func(c *vectorCase) { testOlderVectors(c, driver) }
	}
	for _, metric := range driver.Open(t).Capabilities().DistanceMetrics {
		cases["ranks by "+string(metric)] = func(c *vectorCase) { testRanking(c, metric) }
	}
	for name, run := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run(newVectorCase(t, driver.Open(t)))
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
	return c.searchScope(spec, models.SearchScope{Metadata: filter})
}

func (c *vectorCase) searchScope(spec storage.IndexSpec, scope models.SearchScope) []models.ScoredHit {
	c.Helper()
	hits, err := c.store.Search(c.ctx, spec, storage.VectorQuery{
		Embedding: pointingX,
		Limit:     searchLimit,
		Scope:     scope,
	})
	if err != nil {
		c.Fatalf("search in %+v: %v", scope, err)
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
	c.write(c.spec, c.arcTowardsX(total)...)
	c.wantFirst(c.search(c.spec, nil), total-1)
}

func testOwnerFilter(c *vectorCase) {
	mine := c.record(0, pointingX, map[string]any{"agent_id": "from-metadata"})
	mine.AgentID, mine.Namespace, mine.SessionID = `agent "a"`, "work", "s-1"
	theirs := c.record(1, leaningX, nil)
	theirs.AgentID, theirs.Namespace, theirs.SessionID = "agent-b", "home", "s-2"
	theirs.MemoryType = models.MemoryTypeEpisodic
	ownerless := c.record(2, pointingY, nil)
	c.write(c.spec, mine, theirs, ownerless)

	for _, scope := range []models.SearchScope{
		{AgentID: mine.AgentID},
		{Namespace: mine.Namespace},
		{SessionID: mine.SessionID},
		{AgentID: mine.AgentID, Namespace: mine.Namespace, SessionID: mine.SessionID, MemoryType: mine.MemoryType},
		{Metadata: map[string]any{"agent_id": "from-metadata"}},
	} {
		c.wantFound(c.searchScope(c.spec, scope), 0)
	}
	c.wantFound(c.searchScope(c.spec, models.SearchScope{MemoryType: models.MemoryTypeEpisodic}), 1)
	c.wantFound(c.searchScope(c.spec, models.SearchScope{AgentID: mine.AgentID, Namespace: theirs.Namespace}))
}

func testOwnerInCrowd(c *vectorCase) {
	records := c.arcTowardsX(crowdSize)
	for i := range records {
		records[i].AgentID = "crowd"
	}
	records[0].AgentID = "quiet"
	c.write(c.spec, records...)
	c.wantFound(c.searchScope(c.spec, models.SearchScope{AgentID: "quiet"}), 0)
}

func testOlderVectors(c *vectorCase, driver VectorDriver) {
	older := c.record(0, leaningX, nil)
	if err := driver.WriteOlderVector(c.ctx, c.store, c.spec, older); err != nil {
		c.Fatalf("writing an older vector: %v", err)
	}
	reopened := driver.Open(c.T)
	c.Cleanup(func() { _ = reopened.Close() })
	c.store = reopened

	theirs := c.record(1, pointingX, nil)
	theirs.AgentID = "agent-b"
	mine := c.record(2, pointingY, nil)
	mine.AgentID = "agent-a"
	c.write(c.spec, theirs, mine)
	scope := models.SearchScope{AgentID: "agent-a"}
	c.wantFound(c.searchScope(c.spec, scope), 0, 2)

	older.AgentID = "agent-b"
	c.write(c.spec, older)
	c.wantFound(c.searchScope(c.spec, scope), 2)
}

func (c *vectorCase) arcTowardsX(total int) []storage.VectorRecord {
	records := make([]storage.VectorRecord, total)
	for i := range records {
		angle := math.Pi * float64(total-1-i) / float64(total)
		records[i] = c.record(i, []float32{float32(math.Cos(angle)), float32(math.Sin(angle)), 0}, nil)
	}
	return records
}

func (c *vectorCase) wantFirst(hits []models.ScoredHit, number int) {
	c.Helper()
	if len(hits) == 0 || hits[0].MemoryID != c.id(number) {
		c.Fatalf("got %+v want memory %d first", hits, number)
	}
}
