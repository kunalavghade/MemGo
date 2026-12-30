package main

import (
	"context"
	"fmt"

	"golang.org/x/sync/errgroup"

	"github.com/kunalavghade/MemGo/internal/config"
	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/worker"
)

func (s *service) startWorkers(ctx context.Context, group *errgroup.Group) {
	runner := worker.NewRunner(s.matching, worker.Options{
		Concurrency: s.cfg.WorkerConcurrency,
		PollTimeout: s.cfg.PollTimeout,
		MaxRetries:  s.cfg.MaxRetries,
		Logger:      s.logger,
		Observer:    s.metrics,
	})
	runner.Register(models.QueueIndexing, newProjector(s.cfg, s.deps, s.routing).HandleTask)
	reflector := s.newReflector()
	runner.Register(models.QueueReflection, reflector.HandleTask)
	if s.deps.completer != nil {
		runner.Register(models.QueueExtraction, s.newExtractor().HandleTask)
		runner.Register(models.QueueConflict, s.newConflictResolver().HandleTask)
	}

	group.Go(func() error {
		if err := runner.Run(ctx); err != nil {
			return fmt.Errorf("worker stopped: %w", err)
		}
		return nil
	})
	if s.cfg.ReflectionInterval > 0 {
		group.Go(func() error {
			reflector.RunScheduler(ctx, s.cfg.ReflectionInterval, s.logger)
			return nil
		})
	}
	if s.deps.indexes != nil {
		group.Go(func() error {
			maintainVectorIndex(ctx, s.deps.indexes, s.deps.profile, s.cfg.VectorIndexMinRows, s.logger)
			return nil
		})
	}
}

func newProjector(cfg config.Config, deps runtimeDeps, routing *routing) *worker.Projector {
	return worker.NewProjector(worker.ProjectorDeps{
		Metadata:     deps.metadata,
		Vector:       deps.vector,
		VectorPool:   routing.pool,
		Lexical:      deps.lexical,
		Graph:        deps.graph,
		Embedder:     deps.embedder,
		Checkpoints:  deps.checkpoints,
		Sessions:     deps.sessions,
		ContextTurns: cfg.ContextTurns,
		Router:       routing.router,
	})
}

func (s *service) newReflector() *worker.Reflector {
	return worker.NewReflector(worker.ReflectorDeps{
		Expiry:        s.deps.expiry,
		Metadata:      s.deps.metadata,
		History:       s.history,
		Matching:      s.matching,
		Completer:     s.deps.completer,
		BatchSize:     s.cfg.MaxBatchSize,
		Purger:        s.deps.purger,
		TaskRetention: s.cfg.TaskRetention,
	})
}

func (s *service) newExtractor() *worker.Extractor {
	return worker.NewExtractor(worker.ExtractorDeps{
		Completer:  s.deps.completer,
		Metadata:   s.deps.metadata,
		Graph:      s.deps.graph,
		History:    s.history,
		Matching:   s.matching,
		Embedder:   s.deps.embedder,
		Vector:     s.deps.vector,
		VectorPool: s.routing.pool,
		Router:     s.routing.router,
	})
}

func (s *service) newConflictResolver() *worker.ConflictResolver {
	return worker.NewConflictResolver(worker.ConflictResolverDeps{
		Completer: s.deps.completer,
		Metadata:  s.deps.metadata,
		History:   s.history,
		Matching:  s.matching,
	})
}
