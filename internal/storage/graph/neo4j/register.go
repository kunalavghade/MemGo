//go:build neo4j

package neo4j

import (
	"context"

	"github.com/kunalavghade/MemGo/internal/storage"
)

func init() {
	storage.RegisterGraphDriver(DriverName, func(_ context.Context, cfg map[string]any) (storage.GraphStore, error) {
		baseURL, _ := cfg["url"].(string)
		database, _ := cfg["database"].(string)
		username, _ := cfg["username"].(string)
		password, _ := cfg["password"].(string)
		return New(Config{
			BaseURL:  baseURL,
			Database: database,
			Username: username,
			Password: password,
		})
	})
}
