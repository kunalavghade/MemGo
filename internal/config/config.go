package config

import (
	"errors"
	"time"
)

type Role string

const (
	RoleAll      Role = "all"
	RoleFrontend Role = "frontend"
	RoleMatching Role = "matching"
	RoleWorker   Role = "worker"
)

const (
	minTaskLease    = 5 * time.Second
	maxContextTurns = 10
)

type Config struct {
	Role                Role
	HTTPAddr            string
	GRPCAddr            string
	APIKey              string
	TenantAPIKeys       string
	DatabaseURL         string
	VectorProvider      string
	ChromaDBURL         string
	ChromaDBTenant      string
	ChromaDBDatabase    string
	ChromaDBAPIKey      string
	QdrantURL           string
	QdrantAPIKey        string
	QdrantQuantization  string
	MilvusURL           string
	MilvusToken         string
	PineconeURL         string
	PineconeAPIKey      string
	WeaviateURL         string
	WeaviateAPIKey      string
	WeaviateClass       string
	GraphProvider       string
	Neo4jURL            string
	Neo4jDatabase       string
	Neo4jUsername       string
	Neo4jPassword       string
	EmbeddingProvider   string
	EmbeddingURL        string
	EmbeddingModel      string
	ChatURL             string
	ChatModel           string
	EmbeddingDimensions int
	EmbeddingCacheSize  int
	EmbeddingAPIKey     string
	RerankURL           string
	RerankModel         string
	RerankAPIKey        string
	StorageConfigPath   string
	DefaultProfile      string
	RequestTimeout      time.Duration
	StoreTimeout        time.Duration
	QueryEmbedTimeout   time.Duration
	TaskRetention       time.Duration
	ContextTurns        int
	VectorIndexMinRows  int
	ShutdownTimeout     time.Duration
	PollTimeout         time.Duration
	TaskLease           time.Duration
	TaskRecheckInterval time.Duration
	ReflectionInterval  time.Duration
	WorkerConcurrency   int
	MaxBatchSize        int
	MaxRetries          int
	RateLimitRPS        int
	MaxBodyBytes        int64
	OIDCIssuer          string
	OIDCAudience        string
	OIDCTenantClaim     string
	OIDCRoleClaim       string
	OIDCAgentClaim      string
	OIDCNamespaceClaim  string
	TLSCertFile         string
	TLSKeyFile          string
	TLSClientCAFile     string
	MetricsAddr         string
	MemoryQuota         int
	TenantMemoryQuotas  string
	MaskPII             bool
}

func LoadFromEnv() (Config, error) {
	env := &envReader{}
	cfg := Config{
		Role:                Role(env.text("MEMGO_ROLE", "")),
		HTTPAddr:            env.text("MEMGO_HTTP_ADDR", ""),
		GRPCAddr:            env.text("MEMGO_GRPC_ADDR", ""),
		APIKey:              env.text("MEMGO_API_KEY", ""),
		TenantAPIKeys:       env.text("MEMGO_TENANT_API_KEYS", ""),
		DatabaseURL:         env.text("DATABASE_URL", ""),
		VectorProvider:      env.text("VECTOR_STORE_PROVIDER", ""),
		ChromaDBURL:         env.text("CHROMADB_URL", ""),
		ChromaDBTenant:      env.text("CHROMADB_TENANT", ""),
		ChromaDBDatabase:    env.text("CHROMADB_DATABASE", ""),
		ChromaDBAPIKey:      env.text("CHROMADB_API_KEY", ""),
		QdrantURL:           env.text("QDRANT_URL", ""),
		QdrantAPIKey:        env.text("QDRANT_API_KEY", ""),
		QdrantQuantization:  env.text("QDRANT_QUANTIZATION", ""),
		MilvusURL:           env.text("MILVUS_URL", ""),
		MilvusToken:         env.text("MILVUS_TOKEN", ""),
		PineconeURL:         env.text("PINECONE_URL", ""),
		PineconeAPIKey:      env.text("PINECONE_API_KEY", ""),
		WeaviateURL:         env.text("WEAVIATE_URL", ""),
		WeaviateAPIKey:      env.text("WEAVIATE_API_KEY", ""),
		WeaviateClass:       env.text("WEAVIATE_CLASS", ""),
		GraphProvider:       env.text("GRAPH_STORE_PROVIDER", ""),
		Neo4jURL:            env.text("NEO4J_URL", ""),
		Neo4jDatabase:       env.text("NEO4J_DATABASE", ""),
		Neo4jUsername:       env.text("NEO4J_USER", ""),
		Neo4jPassword:       env.text("NEO4J_PASSWORD", ""),
		EmbeddingProvider:   env.text("MEMGO_EMBEDDING_PROVIDER", ""),
		EmbeddingURL:        env.text("MEMGO_EMBEDDING_URL", ""),
		EmbeddingModel:      env.text("MEMGO_EMBEDDING_MODEL", ""),
		ChatURL:             env.text("MEMGO_CHAT_URL", ""),
		ChatModel:           env.text("MEMGO_CHAT_MODEL", ""),
		EmbeddingAPIKey:     env.text("MEMGO_EMBEDDING_API_KEY", ""),
		RerankURL:           env.text("MEMGO_RERANK_URL", ""),
		RerankModel:         env.text("MEMGO_RERANK_MODEL", ""),
		RerankAPIKey:        env.text("MEMGO_RERANK_API_KEY", ""),
		StorageConfigPath:   env.text("MEMGO_STORAGE_CONFIG", ""),
		DefaultProfile:      env.text("MEMGO_DEFAULT_PROFILE", ""),
		RequestTimeout:      env.duration("MEMGO_REQUEST_TIMEOUT", 0),
		StoreTimeout:        env.duration("MEMGO_STORE_TIMEOUT", 0),
		QueryEmbedTimeout:   env.duration("MEMGO_QUERY_EMBED_TIMEOUT", 0),
		TaskRetention:       env.duration("MEMGO_TASK_RETENTION", 7*24*time.Hour),
		ContextTurns:        env.integer("MEMGO_CONTEXT_TURNS", 2),
		VectorIndexMinRows:  env.integer("MEMGO_VECTOR_INDEX_MIN_ROWS", 0),
		ShutdownTimeout:     env.duration("MEMGO_SHUTDOWN_TIMEOUT", 0),
		PollTimeout:         env.duration("MEMGO_POLL_TIMEOUT", 0),
		TaskRecheckInterval: env.duration("MEMGO_TASK_RECHECK_INTERVAL", 0),
		TaskLease:           env.duration("MEMGO_TASK_LEASE", 0),
		ReflectionInterval:  env.duration("MEMGO_REFLECTION_INTERVAL", 0),
		WorkerConcurrency:   env.integer("MEMGO_WORKER_CONCURRENCY", 0),
		EmbeddingDimensions: env.integer("MEMGO_EMBEDDING_DIMENSIONS", 0),
		EmbeddingCacheSize:  env.integer("MEMGO_EMBEDDING_CACHE_SIZE", 256),
		MaxBatchSize:        env.integer("MEMGO_MAX_BATCH_SIZE", 0),
		MaxRetries:          env.integer("MEMGO_MAX_RETRIES", 0),
		RateLimitRPS:        env.integer("MEMGO_RATE_LIMIT_RPS", 0),
		MaxBodyBytes:        env.integer64("MEMGO_MAX_BODY_BYTES", 0),
		OIDCIssuer:          env.text("MEMGO_OIDC_ISSUER", ""),
		OIDCAudience:        env.text("MEMGO_OIDC_AUDIENCE", ""),
		OIDCTenantClaim:     env.text("MEMGO_OIDC_TENANT_CLAIM", "tenant_id"),
		OIDCRoleClaim:       env.text("MEMGO_OIDC_ROLE_CLAIM", "role"),
		OIDCAgentClaim:      env.text("MEMGO_OIDC_AGENT_CLAIM", "agent_id"),
		OIDCNamespaceClaim:  env.text("MEMGO_OIDC_NAMESPACE_CLAIM", "namespace"),
		TLSCertFile:         env.text("MEMGO_TLS_CERT_FILE", ""),
		TLSKeyFile:          env.text("MEMGO_TLS_KEY_FILE", ""),
		TLSClientCAFile:     env.text("MEMGO_TLS_CLIENT_CA_FILE", ""),
		MetricsAddr:         env.text("MEMGO_METRICS_ADDR", ""),
		MemoryQuota:         env.integer("MEMGO_MEMORY_QUOTA", 0),
		TenantMemoryQuotas:  env.text("MEMGO_TENANT_MEMORY_QUOTAS", ""),
		MaskPII:             env.boolean("MEMGO_MASK_PII", false),
	}
	cfg.applyDefaults()
	if err := errors.Join(env.err(), cfg.Validate()); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (c *Config) applyDefaults() {
	if c.Role == "" {
		c.Role = RoleAll
	}
	if c.HTTPAddr == "" {
		c.HTTPAddr = ":8080"
	}
	if c.GRPCAddr == "" {
		c.GRPCAddr = ":9090"
	}
	if c.DefaultProfile == "" {
		c.DefaultProfile = "local-default"
	}
	if c.VectorProvider == "" && c.DatabaseURL != "" {
		c.VectorProvider = "pgvector"
	}
	if c.RequestTimeout <= 0 {
		c.RequestTimeout = 10 * time.Second
	}
	if c.StoreTimeout <= 0 {
		c.StoreTimeout = 250 * time.Millisecond
	}
	if c.QueryEmbedTimeout <= 0 {
		c.QueryEmbedTimeout = min(2*time.Second, c.RequestTimeout)
	}
	if c.VectorIndexMinRows <= 0 {
		c.VectorIndexMinRows = 50000
	}
	if c.ShutdownTimeout <= 0 {
		c.ShutdownTimeout = 15 * time.Second
	}
	if c.PollTimeout <= 0 {
		c.PollTimeout = 30 * time.Second
	}
	if c.TaskRecheckInterval == 0 {
		c.TaskRecheckInterval = 500 * time.Millisecond
	}
	if c.TaskLease == 0 {
		c.TaskLease = time.Minute
	}
	if c.ReflectionInterval == 0 {
		c.ReflectionInterval = 5 * time.Minute
	}
	if c.WorkerConcurrency <= 0 {
		c.WorkerConcurrency = 8
	}
	if c.MaxBatchSize <= 0 {
		c.MaxBatchSize = 256
	}
	if c.MaxRetries <= 0 {
		c.MaxRetries = 3
	}
	if c.MaxBodyBytes <= 0 {
		c.MaxBodyBytes = 1 << 20
	}
}
