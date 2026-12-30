package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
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
}

func LoadFromEnv() (Config, error) {
	cfg := Config{
		Role:               Role(os.Getenv("MEMGO_ROLE")),
		HTTPAddr:           os.Getenv("MEMGO_HTTP_ADDR"),
		GRPCAddr:           os.Getenv("MEMGO_GRPC_ADDR"),
		APIKey:             os.Getenv("MEMGO_API_KEY"),
		TenantAPIKeys:      os.Getenv("MEMGO_TENANT_API_KEYS"),
		DatabaseURL:        os.Getenv("DATABASE_URL"),
		VectorProvider:     os.Getenv("VECTOR_STORE_PROVIDER"),
		ChromaDBURL:        os.Getenv("CHROMADB_URL"),
		ChromaDBTenant:     os.Getenv("CHROMADB_TENANT"),
		ChromaDBDatabase:   os.Getenv("CHROMADB_DATABASE"),
		ChromaDBAPIKey:     os.Getenv("CHROMADB_API_KEY"),
		QdrantURL:          os.Getenv("QDRANT_URL"),
		QdrantAPIKey:       os.Getenv("QDRANT_API_KEY"),
		QdrantQuantization: os.Getenv("QDRANT_QUANTIZATION"),
		MilvusURL:          os.Getenv("MILVUS_URL"),
		MilvusToken:        os.Getenv("MILVUS_TOKEN"),
		PineconeURL:        os.Getenv("PINECONE_URL"),
		PineconeAPIKey:     os.Getenv("PINECONE_API_KEY"),
		WeaviateURL:        os.Getenv("WEAVIATE_URL"),
		WeaviateAPIKey:     os.Getenv("WEAVIATE_API_KEY"),
		WeaviateClass:      os.Getenv("WEAVIATE_CLASS"),
		GraphProvider:      os.Getenv("GRAPH_STORE_PROVIDER"),
		Neo4jURL:           os.Getenv("NEO4J_URL"),
		Neo4jDatabase:      os.Getenv("NEO4J_DATABASE"),
		Neo4jUsername:      os.Getenv("NEO4J_USER"),
		Neo4jPassword:      os.Getenv("NEO4J_PASSWORD"),
		EmbeddingProvider:  os.Getenv("MEMGO_EMBEDDING_PROVIDER"),
		EmbeddingURL:       os.Getenv("MEMGO_EMBEDDING_URL"),
		EmbeddingModel:     os.Getenv("MEMGO_EMBEDDING_MODEL"),
		ChatURL:            os.Getenv("MEMGO_CHAT_URL"),
		ChatModel:          os.Getenv("MEMGO_CHAT_MODEL"),
		EmbeddingAPIKey:    os.Getenv("MEMGO_EMBEDDING_API_KEY"),
		RerankURL:          os.Getenv("MEMGO_RERANK_URL"),
		RerankModel:        os.Getenv("MEMGO_RERANK_MODEL"),
		RerankAPIKey:       os.Getenv("MEMGO_RERANK_API_KEY"),
		StorageConfigPath:  os.Getenv("MEMGO_STORAGE_CONFIG"),
		DefaultProfile:     os.Getenv("MEMGO_DEFAULT_PROFILE"),
	}

	var errs []error
	if v, ok, err := readDurationEnv("MEMGO_REQUEST_TIMEOUT"); err != nil {
		errs = append(errs, err)
	} else if ok {
		cfg.RequestTimeout = v
	}
	if v, ok, err := readDurationEnv("MEMGO_STORE_TIMEOUT"); err != nil {
		errs = append(errs, err)
	} else if ok {
		cfg.StoreTimeout = v
	}
	if v, ok, err := readDurationEnv("MEMGO_QUERY_EMBED_TIMEOUT"); err != nil {
		errs = append(errs, err)
	} else if ok {
		cfg.QueryEmbedTimeout = v
	}
	if v, ok, err := readDurationEnv("MEMGO_TASK_RETENTION"); err != nil {
		errs = append(errs, err)
	} else if ok {
		cfg.TaskRetention = v
	} else {
		cfg.TaskRetention = 7 * 24 * time.Hour
	}
	if v, ok, err := readIntEnv("MEMGO_CONTEXT_TURNS"); err != nil {
		errs = append(errs, err)
	} else if ok {
		cfg.ContextTurns = v
	} else {
		cfg.ContextTurns = 2
	}
	if v, ok, err := readIntEnv("MEMGO_VECTOR_INDEX_MIN_ROWS"); err != nil {
		errs = append(errs, err)
	} else if ok {
		cfg.VectorIndexMinRows = v
	}
	if v, ok, err := readDurationEnv("MEMGO_SHUTDOWN_TIMEOUT"); err != nil {
		errs = append(errs, err)
	} else if ok {
		cfg.ShutdownTimeout = v
	}
	if v, ok, err := readDurationEnv("MEMGO_POLL_TIMEOUT"); err != nil {
		errs = append(errs, err)
	} else if ok {
		cfg.PollTimeout = v
	}
	if v, ok, err := readDurationEnv("MEMGO_TASK_RECHECK_INTERVAL"); err != nil {
		return Config{}, err
	} else if ok {
		cfg.TaskRecheckInterval = v
	}
	if v, ok, err := readDurationEnv("MEMGO_TASK_LEASE"); err != nil {
		errs = append(errs, err)
	} else if ok {
		cfg.TaskLease = v
	}
	if v, ok, err := readDurationEnv("MEMGO_REFLECTION_INTERVAL"); err != nil {
		errs = append(errs, err)
	} else if ok {
		cfg.ReflectionInterval = v
	}
	if v, ok, err := readIntEnv("MEMGO_WORKER_CONCURRENCY"); err != nil {
		errs = append(errs, err)
	} else if ok {
		cfg.WorkerConcurrency = v
	}
	if v, ok, err := readIntEnv("MEMGO_EMBEDDING_DIMENSIONS"); err != nil {
		errs = append(errs, err)
	} else if ok {
		cfg.EmbeddingDimensions = v
	}
	if v, ok, err := readIntEnv("MEMGO_EMBEDDING_CACHE_SIZE"); err != nil {
		errs = append(errs, err)
	} else if ok {
		cfg.EmbeddingCacheSize = v
	} else {
		cfg.EmbeddingCacheSize = 256
	}
	if v, ok, err := readIntEnv("MEMGO_MAX_BATCH_SIZE"); err != nil {
		errs = append(errs, err)
	} else if ok {
		cfg.MaxBatchSize = v
	}
	if v, ok, err := readIntEnv("MEMGO_MAX_RETRIES"); err != nil {
		errs = append(errs, err)
	} else if ok {
		cfg.MaxRetries = v
	}
	if v, ok, err := readIntEnv("MEMGO_RATE_LIMIT_RPS"); err != nil {
		errs = append(errs, err)
	} else if ok {
		cfg.RateLimitRPS = v
	}
	if v, ok, err := readInt64Env("MEMGO_MAX_BODY_BYTES"); err != nil {
		errs = append(errs, err)
	} else if ok {
		cfg.MaxBodyBytes = v
	}

	cfg.applyDefaults()
	if err := cfg.Validate(); err != nil {
		errs = append(errs, err)
	}
	if len(errs) > 0 {
		return Config{}, errors.Join(errs...)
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

func (c Config) Validate() error {
	var errs []error
	switch c.Role {
	case RoleAll, RoleFrontend, RoleMatching, RoleWorker:
	default:
		errs = append(errs, fmt.Errorf("invalid role %q", c.Role))
	}
	if c.HTTPAddr == "" {
		errs = append(errs, errors.New("http addr is required"))
	}
	if c.StoreTimeout > c.RequestTimeout {
		errs = append(errs, errors.New("store timeout must not exceed request timeout"))
	}
	if c.TaskRecheckInterval < 0 {
		errs = append(errs, errors.New("task recheck interval must be positive"))
	}
	if c.TaskLease < minTaskLease {
		errs = append(errs, fmt.Errorf("task lease must be at least %s", minTaskLease))
	}
	if c.QueryEmbedTimeout > c.RequestTimeout {
		errs = append(errs, errors.New("query embed timeout must not exceed request timeout"))
	}
	if c.TaskRetention < 0 {
		errs = append(errs, errors.New("task retention must not be negative"))
	}
	if c.ContextTurns < 0 || c.ContextTurns > maxContextTurns {
		errs = append(errs, fmt.Errorf("context turns must be between 0 and %d", maxContextTurns))
	}
	if c.WorkerConcurrency < 1 {
		errs = append(errs, errors.New("worker concurrency must be at least 1"))
	}
	if c.MaxBatchSize < 1 {
		errs = append(errs, errors.New("max batch size must be at least 1"))
	}
	if c.MaxRetries < 0 {
		errs = append(errs, errors.New("max retries must not be negative"))
	}
	if c.RateLimitRPS < 0 {
		errs = append(errs, errors.New("rate limit rps must not be negative"))
	}
	if c.ReflectionInterval < 0 {
		errs = append(errs, errors.New("reflection interval must not be negative"))
	}
	if c.VectorProvider == "chromadb" && c.ChromaDBURL == "" {
		errs = append(errs, errors.New("CHROMADB_URL is required when VECTOR_STORE_PROVIDER=chromadb"))
	}
	if c.VectorProvider == "qdrant" && c.QdrantURL == "" {
		errs = append(errs, errors.New("QDRANT_URL is required when VECTOR_STORE_PROVIDER=qdrant"))
	}
	if c.VectorProvider == "milvus" && c.MilvusURL == "" {
		errs = append(errs, errors.New("MILVUS_URL is required when VECTOR_STORE_PROVIDER=milvus"))
	}
	if c.VectorProvider == "pinecone" && c.PineconeURL == "" {
		errs = append(errs, errors.New("PINECONE_URL is required when VECTOR_STORE_PROVIDER=pinecone"))
	}
	if c.VectorProvider == "weaviate" && c.WeaviateURL == "" {
		errs = append(errs, errors.New("WEAVIATE_URL is required when VECTOR_STORE_PROVIDER=weaviate"))
	}
	if c.GraphProvider == "neo4j" && c.Neo4jURL == "" {
		errs = append(errs, errors.New("NEO4J_URL is required when GRAPH_STORE_PROVIDER=neo4j"))
	}
	if c.EmbeddingURL != "" && c.EmbeddingModel == "" {
		errs = append(errs, errors.New("MEMGO_EMBEDDING_MODEL is required when MEMGO_EMBEDDING_URL is set"))
	}
	if c.EmbeddingProvider != "" && c.EmbeddingModel == "" {
		errs = append(errs, errors.New("MEMGO_EMBEDDING_MODEL is required when MEMGO_EMBEDDING_PROVIDER is set"))
	}
	if c.EmbeddingDimensions < 0 {
		errs = append(errs, errors.New("MEMGO_EMBEDDING_DIMENSIONS must not be negative"))
	}
	if c.MaxBodyBytes < 1 {
		errs = append(errs, errors.New("max body bytes must be at least 1"))
	}
	return errors.Join(errs...)
}

func readDurationEnv(key string) (time.Duration, bool, error) {
	raw, ok := os.LookupEnv(key)
	if !ok || raw == "" {
		return 0, false, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, false, fmt.Errorf("parsing %s: %w", key, err)
	}
	return d, true, nil
}

func readIntEnv(key string) (int, bool, error) {
	raw, ok := os.LookupEnv(key)
	if !ok || raw == "" {
		return 0, false, nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return 0, false, fmt.Errorf("parsing %s: %w", key, err)
	}
	return v, true, nil
}

func readInt64Env(key string) (int64, bool, error) {
	raw, ok := os.LookupEnv(key)
	if !ok || raw == "" {
		return 0, false, nil
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, false, fmt.Errorf("parsing %s: %w", key, err)
	}
	return v, true, nil
}
