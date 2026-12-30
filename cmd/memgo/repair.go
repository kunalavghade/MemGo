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
	"github.com/kunalavghade/MemGo/internal/history"
	"github.com/kunalavghade/MemGo/internal/matching"
	"github.com/kunalavghade/MemGo/internal/worker"
)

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
