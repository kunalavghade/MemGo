//go:build integration

package milvus

import (
	"os"
	"testing"

	"github.com/kunalavghade/MemGo/internal/storage"
	"github.com/kunalavghade/MemGo/internal/storage/storagetest"
)

func TestIntegrationMilvus(t *testing.T) {
	baseURL := os.Getenv("MILVUS_URL")
	if baseURL == "" {
		t.Skip("MILVUS_URL not set")
	}
	storagetest.RunVectorStore(t, func(t *testing.T) storage.VectorStore {
		store, err := New(Config{
			BaseURL: baseURL,
			Token:   os.Getenv("MILVUS_TOKEN"),
		})
		if err != nil {
			t.Fatalf("new milvus store: %v", err)
		}
		return store
	})
}
