package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os/signal"
	"syscall"

	"github.com/kunalavghade/MemGo/internal/config"
	"github.com/kunalavghade/MemGo/internal/storage"
	"github.com/kunalavghade/MemGo/internal/worker"
)

func runBackfill(args []string, logger *slog.Logger) error {
	cfg, err := config.LoadFromEnv()
	if err != nil {
		return fmt.Errorf("loading config: %w", err)
	}

	fs := flag.NewFlagSet("backfill", flag.ContinueOnError)
	tenantID := fs.String("tenant", "", "tenant UUID to backfill")
	profileName := fs.String("profile", cfg.DefaultProfile, "target storage profile name")
	batchSize := fs.Int("batch-size", cfg.MaxBatchSize, "events per replay batch")
	reindex := fs.Bool("reindex", false, "write every memory again instead of resuming")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parsing backfill flags: %w", err)
	}
	if *tenantID == "" {
		return errors.New("backfill requires --tenant")
	}
	if *profileName == "" {
		return errors.New("backfill requires --profile")
	}
	if cfg.DatabaseURL == "" {
		return errors.New("backfill requires DATABASE_URL")
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	deps, err := initRuntimeDeps(ctx, cfg, logger)
	if err != nil {
		return err
	}
	defer deps.closeFn()

	routing, err := openRouting(ctx, cfg, deps)
	if err != nil {
		return err
	}
	defer routing.close()

	target, found := findProfile(routing.profiles, *profileName)
	if !found {
		return fmt.Errorf("target profile %q not found", *profileName)
	}

	projector := newProjector(cfg, deps, routing)
	processed, err := projector.BackfillTenant(ctx, deps.events, worker.BackfillRequest{
		TenantID:  *tenantID,
		Profile:   target,
		BatchSize: *batchSize,
		FromStart: *reindex,
	})
	if err != nil {
		return fmt.Errorf("backfilling tenant %s to profile %s: %w", *tenantID, target.Name, err)
	}
	logger.Info("backfill completed", "tenant_id", *tenantID, "profile", target.Name, "processed", processed)
	return nil
}

func findProfile(profiles []storage.Profile, name string) (storage.Profile, bool) {
	for _, p := range profiles {
		if p.Name == name {
			return p, true
		}
	}
	return storage.Profile{}, false
}
