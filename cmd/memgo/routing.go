package main

import (
	"context"
	"fmt"

	"github.com/kunalavghade/MemGo/internal/config"
	"github.com/kunalavghade/MemGo/internal/storage"
)

type routing struct {
	pool     *storage.Pool
	router   *storage.Router
	profiles []storage.Profile
}

func openRouting(ctx context.Context, cfg config.Config, deps runtimeDeps) (*routing, error) {
	pool := storage.NewPool(storage.DefaultRegistry(), deps.vector)
	if cfg.StorageConfigPath == "" {
		profiles := []storage.Profile{deps.profile}
		router, err := storage.NewRouter(cfg.DefaultProfile, profiles, nil)
		if err != nil {
			return nil, fmt.Errorf("initializing storage router: %w", err)
		}
		return &routing{pool: pool, router: router, profiles: profiles}, nil
	}
	router, profiles, err := storage.LoadRouterFromFile(cfg.StorageConfigPath, cfg.EmbeddingModel, cfg.EmbeddingDimensions)
	if err != nil {
		return nil, fmt.Errorf("loading storage config %s: %w", cfg.StorageConfigPath, err)
	}
	if err := pool.OpenProfiles(ctx, profiles); err != nil {
		_ = pool.Close()
		return nil, fmt.Errorf("opening profile vector stores: %w", err)
	}
	return &routing{pool: pool, router: router, profiles: profiles}, nil
}

func (r *routing) close() {
	_ = r.pool.Close()
}
