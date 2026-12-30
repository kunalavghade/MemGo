package storage

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/kunalavghade/MemGo/internal/models"
)

func TestParseRouterConfig(t *testing.T) {
	raw := []byte(`{
		"default_profile": "local-default",
		"storage_profiles": [
			{"name": "local-default", "vector": {"provider": "pgvector", "dimensions": 384, "metric": "cosine"}},
			{"name": "dev-chroma", "vector": {"provider": "chromadb", "url": "http://chromadb:8000", "dimensions": 768, "metric": "cosine"}, "isolation": "collection_per_tenant"}
		],
		"routing_rules": [
			{"match": {"tenant_id": "t-chroma"}, "profile": "dev-chroma"}
		]
	}`)

	router, profiles, err := ParseRouterConfig(raw, "nomic", 768)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(profiles) != 2 {
		t.Fatalf("got %d profiles want 2", len(profiles))
	}
	if got := router.Resolve("t-chroma", models.MemoryTypeSemantic).Name; got != "dev-chroma" {
		t.Fatalf("got profile %q want dev-chroma", got)
	}
	if got := router.Resolve("t-other", models.MemoryTypeSemantic).Name; got != "local-default" {
		t.Fatalf("got profile %q want local-default", got)
	}
}

func TestParseRouterConfigRejectsUnknownFields(t *testing.T) {
	raw := []byte(`{"default_profile":"local-default","storage_profiles":[{"name":"local-default"}],"extra":true}`)
	_, _, err := ParseRouterConfig(raw, "nomic", 768)
	if !errors.Is(err, models.ErrInvalidInput) {
		t.Fatalf("got error %v want ErrInvalidInput", err)
	}
}

func TestLoadRouterFromFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "storage.json")
	content := []byte(`{"default_profile":"local-default","storage_profiles":[{"name":"local-default","vector":{"provider":"pgvector"}}]}`)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatalf("write temp config: %v", err)
	}

	router, _, err := LoadRouterFromFile(path, "nomic", 768)
	if err != nil {
		t.Fatalf("load router from file: %v", err)
	}
	if got := router.Resolve("any", models.MemoryTypeEpisodic).Name; got != "local-default" {
		t.Fatalf("got profile %q want local-default", got)
	}

	if _, _, err := LoadRouterFromFile(filepath.Join(dir, "missing.json"), "nomic", 768); err == nil {
		t.Fatalf("expected error for missing file")
	}
}

func TestProfilesWithoutVectorSettingsUseTheServersEmbedder(t *testing.T) {
	raw := []byte(`{"default_profile":"plain","storage_profiles":[{"name":"plain","vector":{"provider":"qdrant"}}]}`)
	router, _, err := ParseRouterConfig(raw, "nomic", 768)
	if err != nil {
		t.Fatal(err)
	}
	want := IndexSpec{Profile: "plain", TenantID: "t-1", ModelID: "nomic", Dimensions: 768, Metric: MetricCosine}
	if got := router.Resolve("t-1", models.MemoryTypeSemantic).IndexSpec("t-1"); got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}
}
