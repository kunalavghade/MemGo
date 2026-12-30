//go:build integration

package neo4j

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/kunalavghade/MemGo/internal/models"
)

func TestIntegrationNeo4j(t *testing.T) {
	baseURL := os.Getenv("NEO4J_URL")
	if baseURL == "" {
		t.Skip("NEO4J_URL not set")
	}
	store, err := New(Config{
		BaseURL:  baseURL,
		Database: os.Getenv("NEO4J_DATABASE"),
		Username: os.Getenv("NEO4J_USER"),
		Password: os.Getenv("NEO4J_PASSWORD"),
	})
	if err != nil {
		t.Fatalf("new neo4j store: %v", err)
	}
	defer func() { _ = store.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	tenantID := fmt.Sprintf("contract-%d", time.Now().UnixNano())
	t.Cleanup(func() {
		for _, id := range []string{"a", "b", "c", "d"} {
			_ = store.DeleteMemory(context.Background(), tenantID, id)
		}
	})
	edges := []models.Edge{
		{MemoryID: "a", RelatedMemoryID: "b", RelationType: "RELATED_TO"},
		{MemoryID: "b", RelatedMemoryID: "c", RelationType: "SUPPORTS"},
		{MemoryID: "c", RelatedMemoryID: "d", RelationType: "RELATED_TO"},
		{MemoryID: "c", RelatedMemoryID: "a", RelationType: "RELATED_TO"},
	}
	for range 2 {
		if err := store.UpsertEdges(ctx, tenantID, edges); err != nil {
			t.Fatalf("upsert edges: %v", err)
		}
	}
	traverse := func(tenant string) []models.ScoredHit {
		t.Helper()
		hits, err := store.Traverse(ctx, tenant, []string{"a"}, 2, 5)
		if err != nil {
			t.Fatalf("traverse: %v", err)
		}
		return hits
	}

	hits := traverse(tenantID)
	if len(hits) != 2 || hits[0].MemoryID != "b" || hits[1].MemoryID != "c" {
		t.Fatalf("got %+v want b then c, without d or the start", hits)
	}
	if hits[0].Score != 1 || hits[1].Score != 0.5 {
		t.Fatalf("scores must fall with distance, got %+v", hits)
	}
	if leaked := traverse(tenantID + "-other"); len(leaked) != 0 {
		t.Fatalf("another tenant sees %+v", leaked)
	}
	if err := store.DeleteMemory(ctx, tenantID, "b"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if left := traverse(tenantID); len(left) != 0 {
		t.Fatalf("got %+v after deleting the only path", left)
	}
}
