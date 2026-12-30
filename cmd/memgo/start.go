package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os/signal"
	"syscall"

	"golang.org/x/sync/errgroup"

	"github.com/kunalavghade/MemGo/internal/config"
	"github.com/kunalavghade/MemGo/internal/history"
	"github.com/kunalavghade/MemGo/internal/matching"
	"github.com/kunalavghade/MemGo/internal/metrics"
	"github.com/kunalavghade/MemGo/internal/telemetry"
)

type service struct {
	cfg      config.Config
	deps     runtimeDeps
	routing  *routing
	history  *history.Service
	matching *matching.Service
	metrics  *metrics.Metrics
	logger   *slog.Logger
}

func runStart(args []string, logger *slog.Logger) error {
	cfg, err := startConfig(args)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	flushTraces, err := telemetry.Setup(ctx, version)
	if err != nil {
		return err
	}
	defer func() {
		flushCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
		defer cancel()
		if err := flushTraces(flushCtx); err != nil {
			logger.Warn("flushing traces failed", "error", err)
		}
	}()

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

	svc := &service{
		cfg:      cfg,
		deps:     deps,
		routing:  routing,
		history:  history.NewService(deps.events),
		matching: matching.NewService(deps.tasks, matching.WithTaskLease(cfg.TaskLease), matching.WithRecheckInterval(cfg.TaskRecheckInterval)),
		metrics:  metrics.New(),
		logger:   logger,
	}
	svc.metrics.WatchQueues(deps.queues)
	return svc.run(ctx)
}

func startConfig(args []string) (config.Config, error) {
	cfg, err := config.LoadFromEnv()
	if err != nil {
		return config.Config{}, fmt.Errorf("loading config: %w", err)
	}
	fs := flag.NewFlagSet("start", flag.ContinueOnError)
	role := fs.String("role", string(cfg.Role), "server role: all, frontend, matching, worker")
	httpAddr := fs.String("http-addr", cfg.HTTPAddr, "HTTP listen address")
	if err := fs.Parse(args); err != nil {
		return config.Config{}, fmt.Errorf("parsing flags: %w", err)
	}
	cfg.Role, cfg.HTTPAddr = config.Role(*role), *httpAddr
	if err := cfg.Validate(); err != nil {
		return config.Config{}, fmt.Errorf("invalid config: %w", err)
	}
	return cfg, nil
}

func (s *service) run(ctx context.Context) error {
	group, ctx := errgroup.WithContext(ctx)
	if s.cfg.Role == config.RoleAll || s.cfg.Role == config.RoleWorker {
		s.startWorkers(ctx, group)
	}
	if s.cfg.Role == config.RoleAll || s.cfg.Role == config.RoleFrontend {
		closeAPI, err := s.startAPI(ctx, group)
		if err != nil {
			return s.abort(group, err)
		}
		defer closeAPI()
	}
	if s.cfg.MetricsAddr != "" {
		s.startMetrics(ctx, group)
	}
	group.Go(func() error {
		<-ctx.Done()
		return nil
	})
	return group.Wait()
}

func (s *service) abort(group *errgroup.Group, cause error) error {
	group.Go(func() error { return cause })
	return group.Wait()
}
