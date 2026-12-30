package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/kunalavghade/MemGo/internal/frontend"
	"github.com/kunalavghade/MemGo/internal/storage"
)

const indexCheckInterval = time.Hour

type vectorIndexer interface {
	EnsureIndexAbove(ctx context.Context, spec storage.IndexSpec, minRows int) (bool, error)
}

func maintainVectorIndex(ctx context.Context, indexer vectorIndexer, profile storage.Profile, minRows int, logger *slog.Logger) {
	spec := storage.IndexSpec{
		Profile:    profile.Name,
		ModelID:    profile.Vector.EmbeddingModel,
		Dimensions: profile.Vector.Dimensions,
		Metric:     profile.Vector.Metric,
	}
	if spec.ModelID == "" || spec.Dimensions <= 0 {
		return
	}
	ticker := time.NewTicker(indexCheckInterval)
	defer ticker.Stop()
	for {
		isIndexed, err := indexer.EnsureIndexAbove(ctx, spec, minRows)
		if err != nil && ctx.Err() == nil {
			logger.Error("building vector index failed", "model", spec.ModelID, "error", err)
		}
		if isIndexed && err == nil {
			logger.Info("vector index is ready", "model", spec.ModelID)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func warmEmbedder(ctx context.Context, embedder frontend.QueryEmbedder, logger *slog.Logger) {
	warmCtx, cancel := context.WithTimeout(ctx, llmTimeout)
	defer cancel()
	if _, err := embedder.EmbedBatch(warmCtx, []string{"warm up"}); err != nil && ctx.Err() == nil {
		logger.Warn("embedding model did not warm up, first searches may use keywords only", "error", err)
	}
}
