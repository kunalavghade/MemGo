package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/kunalavghade/MemGo/internal/config"
	"github.com/kunalavghade/MemGo/internal/frontend"
	"github.com/kunalavghade/MemGo/internal/history"
	"github.com/kunalavghade/MemGo/internal/matching"
	"github.com/kunalavghade/MemGo/internal/mcp"
	"github.com/kunalavghade/MemGo/internal/storage"
	"github.com/kunalavghade/MemGo/internal/worker"
	"github.com/kunalavghade/MemGo/pkg/sdk"
)

const (
	version            = "0.2.0"
	defaultServerURL   = "http://localhost:8080"
	indexCheckInterval = time.Hour
)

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

func runRepair(args []string, logger *slog.Logger) error {
	cfg, err := config.LoadFromEnv()
	if err != nil {
		return fmt.Errorf("loading config: %w", err)
	}
	fs := flag.NewFlagSet("repair", flag.ContinueOnError)
	tenantID := fs.String("tenant", "", "tenant UUID to repair")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parsing repair flags: %w", err)
	}
	if *tenantID == "" {
		return errors.New("repair requires --tenant")
	}
	if cfg.DatabaseURL == "" {
		return errors.New("repair requires DATABASE_URL")
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	deps, err := initRuntimeDeps(ctx, cfg, logger)
	if err != nil {
		return err
	}
	defer deps.closeFn()

	failedTasks, _ := deps.tasks.(worker.FailedTaskStore)
	report, err := worker.RepairTenant(ctx, worker.RepairDeps{
		Events:      deps.events,
		Metadata:    deps.metadata,
		History:     history.NewService(deps.events),
		Matching:    matching.NewService(deps.tasks),
		FailedTasks: failedTasks,
	}, *tenantID)
	if err != nil {
		return fmt.Errorf("repairing tenant %s: %w", *tenantID, err)
	}
	logger.Info("repair completed", "tenant_id", *tenantID, "events_scanned", report.EventsScanned,
		"memories_restored", report.MemoriesRestored, "tasks_requeued", report.TasksRequeued)
	return nil
}

func runMCP(args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	serverURL := fs.String("url", envOr("MEMGO_URL", defaultServerURL), "MemGo server URL")
	tenantID := fs.String("tenant", os.Getenv("MEMGO_TENANT_ID"), "tenant UUID that owns the memories")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parsing mcp flags: %w", err)
	}
	if *tenantID == "" {
		return errors.New("mcp requires --tenant or MEMGO_TENANT_ID")
	}
	client, err := sdk.NewClient(sdk.Options{BaseURL: *serverURL, TenantID: *tenantID, APIKey: os.Getenv("MEMGO_API_KEY")})
	if err != nil {
		return fmt.Errorf("connecting mcp to memgo: %w", err)
	}
	defer func() { _ = client.Close() }()

	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	return mcp.NewServer(client, version, logger).Serve(context.Background(), os.Stdin, os.Stdout)
}

func envOr(key string, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
