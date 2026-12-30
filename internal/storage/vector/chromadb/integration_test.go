//go:build integration

package chromadb

import (
	"os"
	"testing"

	"github.com/kunalavghade/MemGo/internal/storage"
	"github.com/kunalavghade/MemGo/internal/storage/storagetest"
)

func TestIntegrationChromaDB(t *testing.T) {
	baseURL := os.Getenv("CHROMADB_URL")
	if baseURL == "" {
		t.Skip("CHROMADB_URL not set")
	}
	storagetest.RunVectorStore(t, func(t *testing.T) storage.VectorStore {
		store, err := New(Config{
			BaseURL:  baseURL,
			Tenant:   os.Getenv("CHROMADB_TENANT"),
			Database: os.Getenv("CHROMADB_DATABASE"),
			APIKey:   os.Getenv("CHROMADB_API_KEY"),
		})
		if err != nil {
			t.Fatalf("new chromadb store: %v", err)
		}
		return store
	})
}
