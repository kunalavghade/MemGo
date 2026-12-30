package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/kunalavghade/MemGo/internal/config"
	"github.com/kunalavghade/MemGo/internal/frontend"
	"github.com/kunalavghade/MemGo/internal/grpcapi"
	"github.com/kunalavghade/MemGo/internal/history"
	"github.com/kunalavghade/MemGo/internal/llm"
	"github.com/kunalavghade/MemGo/internal/matching"
	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
	"github.com/kunalavghade/MemGo/internal/storage/memory"
	"github.com/kunalavghade/MemGo/internal/storage/postgres"
	"github.com/kunalavghade/MemGo/internal/worker"
)

const (
	llmTimeout       = time.Minute
	migrationTimeout = 30 * time.Minute
)

type runtimeDeps struct {
	metadata      storage.MetadataStore
	vector        storage.VectorStore
	lexical       storage.LexicalStore
	graph         storage.GraphStore
	events        history.EventRepository
	tasks         matching.TaskRepository
	checkpoints   worker.CheckpointStore
	expiry        worker.ExpiryStore
	embedder      worker.Embedder
	queryEmbedder frontend.QueryEmbedder
	sessions      storage.SessionStore
	purger        worker.TaskPurger
	indexes       vectorIndexer
	completer     worker.LLMCompleter
	profile       storage.Profile
	closeFn       func()
}

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(os.Args[1:], logger); err != nil {
		logger.Error("memgo exited with error", "error", err)
		os.Exit(1)
	}
}

func run(args []string, logger *slog.Logger) error {
	if len(args) > 0 && args[0] == "backfill" {
		return runBackfill(args[1:], logger)
	}
	if len(args) > 0 && args[0] == "repair" {
		return runRepair(args[1:], logger)
	}
	if len(args) > 0 && args[0] == "mcp" {
		return runMCP(args[1:])
	}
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

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	deps, err := initRuntimeDeps(ctx, cfg, logger)
	if err != nil {
		return err
	}
	defer deps.closeFn()

	historySvc := history.NewService(deps.events)
	matchingSvc := matching.NewService(deps.tasks, matching.WithTaskLease(cfg.TaskLease), matching.WithRecheckInterval(cfg.TaskRecheckInterval))

	vectorPool := storage.NewPool(storage.DefaultRegistry(), deps.vector)
	var router *storage.Router
	if cfg.StorageConfigPath != "" {
		loaded, profiles, err := storage.LoadRouterFromFile(cfg.StorageConfigPath)
		if err != nil {
			return fmt.Errorf("loading storage config: %w", err)
		}
		if err := vectorPool.OpenProfiles(ctx, profiles); err != nil {
			return fmt.Errorf("opening profile vector stores: %w", err)
		}
		router = loaded
		logger.Info("loaded storage router config", "path", cfg.StorageConfigPath, "profiles", len(profiles))
	} else {
		router, err = storage.NewRouter(cfg.DefaultProfile, []storage.Profile{deps.profile}, nil)
		if err != nil {
			return fmt.Errorf("initializing storage router: %w", err)
		}
	}
	defer func() { _ = vectorPool.Close() }()

	var wg sync.WaitGroup
	errCh := make(chan error, 2)

	if cfg.Role == config.RoleAll || cfg.Role == config.RoleWorker {
		runner := worker.NewRunner(matchingSvc, worker.Options{
			Concurrency: cfg.WorkerConcurrency,
			PollTimeout: cfg.PollTimeout,
			MaxRetries:  cfg.MaxRetries,
			Logger:      logger,
		})
		projector := worker.NewProjector(worker.ProjectorDeps{
			Metadata:     deps.metadata,
			Vector:       deps.vector,
			VectorPool:   vectorPool,
			Lexical:      deps.lexical,
			Graph:        deps.graph,
			Embedder:     deps.embedder,
			Checkpoints:  deps.checkpoints,
			Sessions:     deps.sessions,
			ContextTurns: cfg.ContextTurns,
			Router:       router,
		})
		runner.Register(models.QueueIndexing, projector.HandleTask)
		reflector := worker.NewReflector(worker.ReflectorDeps{
			Expiry:        deps.expiry,
			Metadata:      deps.metadata,
			History:       historySvc,
			Matching:      matchingSvc,
			Completer:     deps.completer,
			BatchSize:     cfg.MaxBatchSize,
			Purger:        deps.purger,
			TaskRetention: cfg.TaskRetention,
		})
		if deps.indexes != nil {
			wg.Add(1)
			go func() {
				defer wg.Done()
				maintainVectorIndex(ctx, deps.indexes, deps.profile, cfg.VectorIndexMinRows, logger)
			}()
		}
		runner.Register(models.QueueReflection, reflector.HandleTask)
		if cfg.ReflectionInterval > 0 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				reflector.RunScheduler(ctx, cfg.ReflectionInterval, logger)
			}()
		}
		if deps.completer != nil {
			extractor := worker.NewExtractor(worker.ExtractorDeps{
				Completer:  deps.completer,
				Metadata:   deps.metadata,
				Graph:      deps.graph,
				History:    historySvc,
				Matching:   matchingSvc,
				Embedder:   deps.embedder,
				Vector:     deps.vector,
				VectorPool: vectorPool,
				Router:     router,
			})
			runner.Register(models.QueueExtraction, extractor.HandleTask)
			resolver := worker.NewConflictResolver(worker.ConflictResolverDeps{
				Completer: deps.completer,
				Metadata:  deps.metadata,
				History:   historySvc,
				Matching:  matchingSvc,
			})
			runner.Register(models.QueueConflict, resolver.HandleTask)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := runner.Run(ctx); err != nil {
				errCh <- fmt.Errorf("worker stopped: %w", err)
			}
		}()
	}

	var reranker frontend.Reranker
	if cfg.RerankURL != "" {
		r, err := frontend.NewHTTPReranker(frontend.HTTPRerankerConfig{
			BaseURL: cfg.RerankURL,
			Model:   cfg.RerankModel,
			APIKey:  cfg.RerankAPIKey,
			Timeout: cfg.StoreTimeout,
		})
		if err != nil {
			return fmt.Errorf("initializing reranker: %w", err)
		}
		reranker = r
	}

	if cfg.Role == config.RoleAll || cfg.Role == config.RoleFrontend {
		srv := frontend.NewServer(frontend.Dependencies{
			Metadata:       deps.metadata,
			Vector:         deps.vector,
			VectorPool:     vectorPool,
			Lexical:        deps.lexical,
			Graph:          deps.graph,
			Embedder:       deps.queryEmbedder,
			Reranker:       reranker,
			History:        historySvc,
			Matching:       matchingSvc,
			Checkpoints:    deps.checkpoints,
			Router:         router,
			APIKey:         cfg.APIKey,
			TenantAPIKeys:  cfg.TenantAPIKeys,
			RateLimitRPS:   cfg.RateLimitRPS,
			StoreTimeout:   cfg.StoreTimeout,
			EmbedTimeout:   cfg.QueryEmbedTimeout,
			RequestTimeout: cfg.RequestTimeout,
			MaxBodyBytes:   cfg.MaxBodyBytes,
			Logger:         logger,
		})
		defer srv.Close()
		if deps.queryEmbedder != nil {
			go warmEmbedder(ctx, deps.queryEmbedder, logger)
		}
		httpServer := &http.Server{
			Addr:              cfg.HTTPAddr,
			Handler:           srv.Handler(),
			ReadHeaderTimeout: 5 * time.Second,
		}

		wg.Add(1)
		go func() {
			defer wg.Done()
			logger.Info("memgo listening", "role", cfg.Role, "addr", cfg.HTTPAddr, "vector_provider", deps.profile.Vector.Provider)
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

		if cfg.GRPCAddr != "" {
			grpcLis, err := net.Listen("tcp", cfg.GRPCAddr)
			if err != nil {
				return fmt.Errorf("listening grpc on %s: %w", cfg.GRPCAddr, err)
			}
			grpcServer := grpcapi.NewGRPCServer(srv.Handler(), cfg.APIKey, cfg.RequestTimeout)
			wg.Add(1)
			go func() {
				defer wg.Done()
				logger.Info("memgo grpc listening", "role", cfg.Role, "addr", cfg.GRPCAddr)
				if err := grpcServer.Serve(grpcLis); err != nil {
					errCh <- fmt.Errorf("grpc server failed: %w", err)
				}
			}()
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-ctx.Done()
				grpcServer.GracefulStop()
			}()
		}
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

func runBackfill(args []string, logger *slog.Logger) error {
	cfg, err := config.LoadFromEnv()
	if err != nil {
		return fmt.Errorf("loading config: %w", err)
	}

	fs := flag.NewFlagSet("backfill", flag.ContinueOnError)
	tenantID := fs.String("tenant", "", "tenant UUID to backfill")
	profileName := fs.String("profile", cfg.DefaultProfile, "target storage profile name")
	batchSize := fs.Int("batch-size", cfg.MaxBatchSize, "events per replay batch")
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

	vectorPool := storage.NewPool(storage.DefaultRegistry(), deps.vector)
	profiles := []storage.Profile{deps.profile}
	var router *storage.Router
	if cfg.StorageConfigPath != "" {
		loaded, cfgProfiles, err := storage.LoadRouterFromFile(cfg.StorageConfigPath)
		if err != nil {
			return fmt.Errorf("loading storage config: %w", err)
		}
		if err := vectorPool.OpenProfiles(ctx, cfgProfiles); err != nil {
			return fmt.Errorf("opening profile vector stores: %w", err)
		}
		router = loaded
		profiles = cfgProfiles
	} else {
		router, err = storage.NewRouter(cfg.DefaultProfile, profiles, nil)
		if err != nil {
			return fmt.Errorf("initializing storage router: %w", err)
		}
	}
	defer func() { _ = vectorPool.Close() }()

	target, found := findProfile(profiles, *profileName)
	if !found {
		return fmt.Errorf("target profile %q not found", *profileName)
	}

	projector := worker.NewProjector(worker.ProjectorDeps{
		Metadata:     deps.metadata,
		Vector:       deps.vector,
		VectorPool:   vectorPool,
		Lexical:      deps.lexical,
		Graph:        deps.graph,
		Embedder:     deps.embedder,
		Checkpoints:  deps.checkpoints,
		Sessions:     deps.sessions,
		ContextTurns: cfg.ContextTurns,
		Router:       router,
	})

	processed, err := projector.BackfillTenant(ctx, deps.events, *tenantID, target, *batchSize)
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

type llmClients struct {
	documents worker.Embedder
	queries   frontend.QueryEmbedder
	completer worker.LLMCompleter
	close     func()
}

func initLLMClient(cfg config.Config) (llmClients, error) {
	if cfg.EmbeddingURL == "" && cfg.EmbeddingProvider == "" {
		return llmClients{close: func() {}}, nil
	}
	llmCfg := llm.Config{
		Provider:   cfg.EmbeddingProvider,
		BaseURL:    cfg.EmbeddingURL,
		Model:      cfg.EmbeddingModel,
		ChatModel:  cfg.ChatModel,
		Dimensions: cfg.EmbeddingDimensions,
		APIKey:     cfg.EmbeddingAPIKey,
		Timeout:    max(cfg.RequestTimeout, llmTimeout),
	}
	embedder, err := llm.DefaultRegistry().OpenEmbedder(llmCfg)
	if err != nil {
		return llmClients{}, fmt.Errorf("initializing embedding provider %q: %w", cfg.EmbeddingProvider, err)
	}
	queryCfg := llmCfg
	queryCfg.Purpose = llm.PurposeQuery
	queryEmbedder, err := llm.DefaultRegistry().OpenEmbedder(queryCfg)
	if err != nil {
		return llmClients{}, fmt.Errorf("initializing query embedding provider %q: %w", cfg.EmbeddingProvider, err)
	}
	if cfg.EmbeddingCacheSize > 0 {
		embedder = llm.NewCachedEmbedder(embedder, cfg.EmbeddingCacheSize)
		queryEmbedder = llm.NewCachedEmbedder(queryEmbedder, cfg.EmbeddingCacheSize)
	}
	clients := llmClients{
		documents: llm.WithPurpose(embedder, llm.PurposeDocument),
		queries:   llm.WithPurpose(queryEmbedder, llm.PurposeQuery),
		close: func() {
			_ = embedder.Close()
			_ = queryEmbedder.Close()
		},
	}
	chatCfg := llmCfg
	if cfg.ChatURL != "" {
		chatCfg.BaseURL = cfg.ChatURL
	}
	completer, err := llm.OpenCompleter(chatCfg)
	if err != nil {
		return clients, nil
	}
	closeEmbedders := clients.close
	clients.completer = completer
	clients.close = func() {
		closeEmbedders()
		_ = completer.Close()
	}
	return clients, nil
}

func initRuntimeDeps(ctx context.Context, cfg config.Config, logger *slog.Logger) (runtimeDeps, error) {
	clients, err := initLLMClient(cfg)
	if err != nil {
		return runtimeDeps{}, err
	}

	closeLLM := clients.close
	if cfg.DatabaseURL == "" {
		logger.Warn("DATABASE_URL not set, running with ephemeral in-memory store")
		memStore := memory.NewStore()
		return runtimeDeps{
			metadata:      memStore,
			vector:        memStore,
			lexical:       &memoryLexicalAdapter{store: memStore},
			graph:         memStore,
			events:        memStore,
			tasks:         memStore,
			checkpoints:   memStore,
			expiry:        memStore,
			embedder:      clients.documents,
			queryEmbedder: clients.queries,
			sessions:      memStore,
			completer:     clients.completer,
			profile: storage.Profile{
				Name: cfg.DefaultProfile,
				Vector: storage.BackendConfig{
					Provider:       "in-memory",
					EmbeddingModel: cfg.EmbeddingModel,
					Dimensions:     cfg.EmbeddingDimensions,
					Metric:         storage.MetricCosine,
				},
				Lexical:   storage.BackendConfig{Provider: "in-memory"},
				Graph:     storage.BackendConfig{Provider: "in-memory"},
				Isolation: storage.IsolationSharedFilter,
			},
			closeFn: closeLLM,
		}, nil
	}

	startupCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	pgStore, err := postgres.Open(startupCtx, cfg.DatabaseURL)
	if err != nil {
		closeLLM()
		return runtimeDeps{}, fmt.Errorf("connecting to postgres: %w", err)
	}
	migrateCtx, cancelMigrate := context.WithTimeout(ctx, migrationTimeout)
	defer cancelMigrate()
	if err := pgStore.Migrate(migrateCtx); err != nil {
		closeLLM()
		_ = pgStore.Close()
		return runtimeDeps{}, fmt.Errorf("running database migrations: %w", err)
	}
	logger.Info("connected to postgres and applied migrations")

	pgVector := pgStore.Vector()
	vectorStore := storage.VectorStore(pgVector)
	indexes := vectorIndexer(pgVector)
	vectorProvider := "pgvector"
	closeVector := func() {}
	if cfg.VectorProvider != "" && cfg.VectorProvider != "pgvector" {
		opened, err := storage.DefaultRegistry().OpenVector(startupCtx, cfg.VectorProvider, vectorDriverConfig(cfg))
		if err != nil {
			closeLLM()
			_ = pgStore.Close()
			return runtimeDeps{}, fmt.Errorf("opening vector store %q (check build tags): %w", cfg.VectorProvider, err)
		}
		vectorStore = opened
		indexes = nil
		vectorProvider = opened.Name()
		closeVector = func() { _ = opened.Close() }
	}

	graphStore := storage.GraphStore(pgStore.Graph())
	graphProvider := "postgres_links"
	closeGraph := func() {}
	if cfg.GraphProvider != "" && cfg.GraphProvider != "postgres_links" {
		opened, err := storage.DefaultRegistry().OpenGraph(startupCtx, cfg.GraphProvider, graphDriverConfig(cfg))
		if err != nil {
			closeLLM()
			closeVector()
			_ = pgStore.Close()
			return runtimeDeps{}, fmt.Errorf("opening graph store %q (check build tags): %w", cfg.GraphProvider, err)
		}
		graphStore = opened
		graphProvider = opened.Name()
		closeGraph = func() { _ = opened.Close() }
	}

	return runtimeDeps{
		metadata:      pgStore,
		vector:        vectorStore,
		lexical:       pgStore.Lexical(),
		graph:         graphStore,
		events:        pgStore,
		tasks:         pgStore,
		checkpoints:   pgStore,
		expiry:        pgStore,
		embedder:      clients.documents,
		queryEmbedder: clients.queries,
		sessions:      pgStore,
		purger:        pgStore,
		indexes:       indexes,
		completer:     clients.completer,
		profile: storage.Profile{
			Name: cfg.DefaultProfile,
			Vector: storage.BackendConfig{
				Provider:       vectorProvider,
				EmbeddingModel: cfg.EmbeddingModel,
				Dimensions:     cfg.EmbeddingDimensions,
				Metric:         storage.MetricCosine,
			},
			Lexical:   storage.BackendConfig{Provider: "postgres_tsvector"},
			Graph:     storage.BackendConfig{Provider: graphProvider},
			Isolation: storage.IsolationSharedFilter,
		},
		closeFn: func() {
			closeLLM()
			closeVector()
			closeGraph()
			_ = pgStore.Close()
		},
	}, nil
}

func vectorDriverConfig(cfg config.Config) map[string]any {
	switch cfg.VectorProvider {
	case "chromadb":
		return map[string]any{
			"url":      cfg.ChromaDBURL,
			"tenant":   cfg.ChromaDBTenant,
			"database": cfg.ChromaDBDatabase,
			"api_key":  cfg.ChromaDBAPIKey,
		}
	case "qdrant":
		return map[string]any{
			"url":          cfg.QdrantURL,
			"api_key":      cfg.QdrantAPIKey,
			"quantization": cfg.QdrantQuantization,
		}
	case "milvus":
		return map[string]any{
			"url":   cfg.MilvusURL,
			"token": cfg.MilvusToken,
		}
	case "pinecone":
		return map[string]any{
			"url":     cfg.PineconeURL,
			"api_key": cfg.PineconeAPIKey,
		}
	case "weaviate":
		return map[string]any{
			"url":     cfg.WeaviateURL,
			"api_key": cfg.WeaviateAPIKey,
			"class":   cfg.WeaviateClass,
		}
	default:
		return map[string]any{}
	}
}

func graphDriverConfig(cfg config.Config) map[string]any {
	switch cfg.GraphProvider {
	case "neo4j":
		return map[string]any{
			"url":      cfg.Neo4jURL,
			"database": cfg.Neo4jDatabase,
			"username": cfg.Neo4jUsername,
			"password": cfg.Neo4jPassword,
		}
	default:
		return map[string]any{}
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

func (a *memoryLexicalAdapter) Search(ctx context.Context, tenantID string, query storage.LexicalQuery) ([]models.ScoredHit, error) {
	return a.store.SearchLexical(ctx, tenantID, query)
}

func (a *memoryLexicalAdapter) Close() error {
	return a.store.Close()
}
