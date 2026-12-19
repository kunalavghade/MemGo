//go:build integration

package neo4j

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/kunalavghade/MemGo/internal/models"
)

func TestIntegrationNeo4jLifecycle(t *testing.T) {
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

	tenantID := "00000000-0000-4000-8000-000000000099"
	t.Cleanup(func() {
		_ = store.DeleteMemory(context.Background(), tenantID, "smoke-a")
		_ = store.DeleteMemory(context.Background(), tenantID, "smoke-b")
	})

	err = store.UpsertEdges(ctx, tenantID, []models.Edge{
		{MemoryID: "smoke-a", RelatedMemoryID: "smoke-b", RelationType: "RELATED_TO"},
	})
	if err != nil {
		t.Fatalf("upsert edges: %v", err)
	}

	hits, err := store.Traverse(ctx, tenantID, []string{"smoke-a"}, 2, 5)
	if err != nil || len(hits) != 1 || hits[0].MemoryID != "smoke-b" {
		t.Fatalf("unexpected neo4j hits: hits=%+v err=%v", hits, err)
	}
}
