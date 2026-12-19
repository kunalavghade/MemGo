//go:build chromadb

package chromadb

import (
	"context"

	"github.com/kunalavghade/MemGo/internal/storage"
)

func init() {
	storage.RegisterVectorDriver(DriverName, func(_ context.Context, cfg map[string]any) (storage.VectorStore, error) {
		baseURL, _ := cfg["url"].(string)
		tenant, _ := cfg["tenant"].(string)
		database, _ := cfg["database"].(string)
		apiKey, _ := cfg["api_key"].(string)
		return New(Config{
			BaseURL:  baseURL,
			Tenant:   tenant,
			Database: database,
			APIKey:   apiKey,
		})
	})
}
