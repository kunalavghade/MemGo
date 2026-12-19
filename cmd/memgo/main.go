package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/kunalavghade/MemGo/internal/config"
	"github.com/kunalavghade/MemGo/internal/frontend"
	"github.com/kunalavghade/MemGo/internal/history"
	"github.com/kunalavghade/MemGo/internal/matching"
	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
	"github.com/kunalavghade/MemGo/internal/storage/memory"
	"github.com/kunalavghade/MemGo/internal/worker"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(os.Args[1:], logger); err != nil {
		logger.Error("memgo exited with error", "error", err)
		os.Exit(1)
	}
}

func run(args []string, logger *slog.Logger) error {
	if len(args) > 0 && args[0] == "start" {
		args = args[1:]
	}

	cfg, err := config.LoadFromEnv()
	if err != nil {
		return fmt.Errorf("loading config: %w", err)
	}

	fs := flag.NewFlagSet("start", flag.ContinueOnError)
	roleFlag := fs.String("role", string(cfg.Role), "server role: all, frontend, matching, worker")
	httpAddrFlag := fs.String("http-addr", cfg.HTTPAddr, "HTTP listen address")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parsing flags: %w", err)
	}

	cfg.Role = config.Role(*roleFlag)
	cfg.HTTPAddr = *httpAddrFlag
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("invalid config: %w", err)
	}

	memStore := memory.NewStore()
	historySvc := history.NewService(memStore)
	matchingSvc := matching.NewService(memStore)
	lexical := &memoryLexicalAdapter{store: memStore}

	router, err := storage.NewRouter(cfg.DefaultProfile, []storage.Profile{
		{
			Name:      cfg.DefaultProfile,
			Vector:    storage.BackendConfig{Provider: "in-memory", Metric: storage.MetricCosine},
			Lexical:   storage.BackendConfig{Provider: "in-memory"},
			Graph:     storage.BackendConfig{Provider: "in-memory"},
			Isolation: storage.IsolationSharedFilter,
		},
	}, nil)
	if err != nil {
		return fmt.Errorf("initializing storage router: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	var wg sync.WaitGroup
	errCh := make(chan error, 2)

	if cfg.Role == config.RoleAll || cfg.Role == config.RoleWorker {
		runner := worker.NewRunner(matchingSvc, worker.Options{
			Concurrency: cfg.WorkerConcurrency,
			PollTimeout: cfg.PollTimeout,
			MaxRetries:  cfg.MaxRetries,
			Logger:      logger,
		})
		runner.Register(models.QueueIndexing, func(taskCtx context.Context, task models.Task) error {
			tenantID, _ := task.Payload["tenant_id"].(string)
			memoryID, _ := task.Payload["memory_id"].(string)
			mem, err := memStore.GetByID(taskCtx, tenantID, memoryID)
			if err != nil {
				return err
			}
			return lexical.UpsertBatch(taskCtx, tenantID, []models.LexicalDoc{{
				MemoryID:   mem.ID,
				TenantID:   mem.TenantID,
				MemoryType: mem.MemoryType,
				Version:    mem.Version,
				Content:    mem.Content,
				Metadata:   mem.Metadata,
			}})
		})
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := runner.Run(ctx); err != nil {
				errCh <- fmt.Errorf("worker stopped: %w", err)
			}
		}()
	}

	if cfg.Role == config.RoleAll || cfg.Role == config.RoleFrontend {
		srv := frontend.NewServer(frontend.Dependencies{
			Metadata:       memStore,
			Vector:         memStore,
			Lexical:        lexical,
			Graph:          memStore,
			History:        historySvc,
			Matching:       matchingSvc,
			Router:         router,
			StoreTimeout:   cfg.StoreTimeout,
			RequestTimeout: cfg.RequestTimeout,
			MaxBodyBytes:   cfg.MaxBodyBytes,
			Logger:         logger,
		})
		httpServer := &http.Server{
			Addr:              cfg.HTTPAddr,
			Handler:           srv.Handler(),
			ReadHeaderTimeout: 5 * time.Second,
		}

		wg.Add(1)
		go func() {
			defer wg.Done()
			logger.Info("memgo listening", "role", cfg.Role, "addr", cfg.HTTPAddr)
			if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- fmt.Errorf("http server failed: %w", err)
			}
		}()

		wg.Add(1)
		go func() {
			defer wg.Done()
			<-ctx.Done()
			shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
			defer cancel()
			if err := httpServer.Shutdown(shutdownCtx); err != nil {
				logger.Error("http shutdown failed", "error", err)
			}
		}()
	}

	select {
	case err := <-errCh:
		stop()
		wg.Wait()
		return err
	case <-ctx.Done():
		wg.Wait()
		return nil
	}
}

type memoryLexicalAdapter struct {
	store *memory.Store
}

func (a *memoryLexicalAdapter) Name() string {
	return a.store.Name()
}

func (a *memoryLexicalAdapter) Capabilities() storage.Capabilities {
	return a.store.Capabilities()
}

func (a *memoryLexicalAdapter) UpsertBatch(ctx context.Context, tenantID string, docs []models.LexicalDoc) error {
	return a.store.UpsertLexicalBatch(ctx, tenantID, docs)
}

func (a *memoryLexicalAdapter) DeleteBatch(ctx context.Context, tenantID string, memoryIDs []string) error {
	return a.store.DeleteLexicalBatch(ctx, tenantID, memoryIDs)
}

func (a *memoryLexicalAdapter) Search(ctx context.Context, tenantID string, text string, filter map[string]any, limit int) ([]models.ScoredHit, error) {
	return a.store.SearchLexical(ctx, tenantID, text, filter, limit)
}

func (a *memoryLexicalAdapter) Close() error {
	return a.store.Close()
}
