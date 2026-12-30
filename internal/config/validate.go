package config

import (
	"errors"
	"fmt"

	"github.com/kunalavghade/MemGo/internal/models"
)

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
	if (c.OIDCIssuer == "") != (c.OIDCAudience == "") {
		errs = append(errs, errors.New("MEMGO_OIDC_ISSUER and MEMGO_OIDC_AUDIENCE must be set together"))
	}
	if (c.TLSCertFile == "") != (c.TLSKeyFile == "") {
		errs = append(errs, errors.New("MEMGO_TLS_CERT_FILE and MEMGO_TLS_KEY_FILE must be set together"))
	}
	if c.TLSClientCAFile != "" && c.TLSCertFile == "" {
		errs = append(errs, errors.New("MEMGO_TLS_CLIENT_CA_FILE needs MEMGO_TLS_CERT_FILE and MEMGO_TLS_KEY_FILE"))
	}
	if _, err := c.Quotas(); err != nil {
		errs = append(errs, err)
	}
	if c.MaxBodyBytes < 1 {
		errs = append(errs, errors.New("max body bytes must be at least 1"))
	}
	return errors.Join(errs...)
}

func (c Config) Quotas() (models.Quotas, error) {
	return models.ParseQuotas(c.MemoryQuota, c.TenantMemoryQuotas)
}
