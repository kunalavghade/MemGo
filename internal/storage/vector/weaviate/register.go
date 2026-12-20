//go:build weaviate

package weaviate

import (
	"context"

	"github.com/kunalavghade/MemGo/internal/storage"
)

func init() {
	storage.RegisterVectorDriver(DriverName, func(_ context.Context, cfg map[string]any) (storage.VectorStore, error) {
		baseURL, _ := cfg["url"].(string)
		apiKey, _ := cfg["api_key"].(string)
		className, _ := cfg["class"].(string)
		return New(Config{
			BaseURL: baseURL,
			APIKey:  apiKey,
			Class:   className,
		})
	})
}
