//go:build milvus

package milvus

import (
	"context"

	"github.com/kunalavghade/MemGo/internal/storage"
)

func init() {
	storage.RegisterVectorDriver(DriverName, func(_ context.Context, cfg map[string]any) (storage.VectorStore, error) {
		baseURL, _ := cfg["url"].(string)
		token, _ := cfg["token"].(string)
		return New(Config{
			BaseURL: baseURL,
			Token:   token,
		})
	})
}
