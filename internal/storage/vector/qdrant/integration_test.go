//go:build integration

package qdrant

import (
	"os"
	"testing"

	"github.com/kunalavghade/MemGo/internal/storage"
	"github.com/kunalavghade/MemGo/internal/storage/storagetest"
)

func TestIntegrationQdrant(t *testing.T) {
	baseURL := os.Getenv("QDRANT_URL")
	if baseURL == "" {
		t.Skip("QDRANT_URL not set")
	}
	storagetest.RunVectorStore(t, func(t *testing.T) storage.VectorStore {
		store, err := New(Config{
			BaseURL:      baseURL,
			APIKey:       os.Getenv("QDRANT_API_KEY"),
			Quantization: os.Getenv("QDRANT_QUANTIZATION"),
		})
		if err != nil {
			t.Fatalf("new qdrant store: %v", err)
		}
		return store
	})
}
