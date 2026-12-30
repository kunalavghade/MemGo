//go:build integration

package weaviate

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/kunalavghade/MemGo/internal/storage"
	"github.com/kunalavghade/MemGo/internal/storage/storagetest"
)

func TestIntegrationWeaviate(t *testing.T) {
	baseURL := os.Getenv("WEAVIATE_URL")
	if baseURL == "" {
		t.Skip("WEAVIATE_URL not set")
	}
	storagetest.RunVectorStore(t, func(t *testing.T) storage.VectorStore {
		store, err := New(Config{
			BaseURL: baseURL,
			APIKey:  os.Getenv("WEAVIATE_API_KEY"),
			Class:   fmt.Sprintf("Contract%d", time.Now().UnixNano()),
		})
		if err != nil {
			t.Fatalf("new weaviate store: %v", err)
		}
		return store
	})
}
