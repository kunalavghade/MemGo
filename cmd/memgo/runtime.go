package main

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/kunalavghade/MemGo/internal/config"
	"github.com/kunalavghade/MemGo/internal/frontend"
	"github.com/kunalavghade/MemGo/internal/history"
	"github.com/kunalavghade/MemGo/internal/matching"
	"github.com/kunalavghade/MemGo/internal/metrics"
	"github.com/kunalavghade/MemGo/internal/storage"
	"github.com/kunalavghade/MemGo/internal/storage/memory"
	"github.com/kunalavghade/MemGo/internal/storage/postgres"
	"github.com/kunalavghade/MemGo/internal/worker"
)

const (
	startupTimeout   = 15 * time.Second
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
	queues        metrics.QueueReader
	ping          func(ctx context.Context) error
	closeFn       func()
}

func initRuntimeDeps(ctx context.Context, cfg config.Config, logger *slog.Logger) (runtimeDeps, error) {
	quotas, err := cfg.Quotas()
	if err != nil {
		return runtimeDeps{}, err
	}
	clients, err := initLLMClient(cfg)
	if err != nil {
		return runtimeDeps{}, err
	}

	closeLLM := clients.close
	if cfg.DatabaseURL == "" {
		logger.Warn("DATABASE_URL not set, running with ephemeral in-memory store")
		memStore := memory.NewStore()
		memStore.SetQuotas(quotas)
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
			queues:        memStore,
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

	startupCtx, cancel := context.WithTimeout(ctx, startupTimeout)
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

	pgStore.SetQuotas(quotas)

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
		queues:        pgStore,
		ping:          pgStore.Ping,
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
