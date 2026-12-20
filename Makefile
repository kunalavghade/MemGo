.PHONY: fmt vet test test-integration test-smoke smoke-up smoke-down build build-all helm-lint compose-up compose-down run run-full e2e e2e-bench simulate llm-up

MODE ?= memory
BASE_URL ?= http://localhost:8080
CONCURRENCY ?= 16
REQUESTS ?= 400
AGENTS ?= 6
MEMORIES_PER_AGENT ?= 15
POSTGRES_PORT ?= 5432
MEMGO_EMBEDDING_URL ?= http://localhost:11434
MEMGO_EMBEDDING_MODEL ?= nomic-embed-text
MEMGO_CHAT_MODEL ?= qwen2.5:1.5b
MEMGO_EMBEDDING_DIMENSIONS ?= 768

fmt:
	gofmt -w .

vet:
	go vet ./...
	go vet -tags chromadb,qdrant,milvus,neo4j ./...

test:
	go test -race -count=1 ./...

test-integration:
	DATABASE_URL=$${DATABASE_URL:-postgres://memgo:memgo_dev_password@localhost:5432/memgo?sslmode=disable} go test -tags integration -race -count=1 -v ./internal/storage/postgres

test-smoke:
	CHROMADB_URL=$${CHROMADB_URL:-http://localhost:8000} \
	QDRANT_URL=$${QDRANT_URL:-http://localhost:6333} \
	NEO4J_URL=$${NEO4J_URL:-http://localhost:7474} \
	NEO4J_USER=$${NEO4J_USER:-neo4j} \
	NEO4J_PASSWORD=$${NEO4J_PASSWORD:-memgo_dev_password} \
	go test -tags integration -race -count=1 -v ./internal/storage/vector/chromadb ./internal/storage/vector/qdrant ./internal/storage/vector/milvus ./internal/storage/graph/neo4j

smoke-up:
	docker compose -f deployments/docker/docker-compose.smoke.yml up -d
	until curl -sf http://localhost:$${NEO4J_PORT:-7474} >/dev/null; do sleep 2; done

smoke-down:
	docker compose -f deployments/docker/docker-compose.smoke.yml down

build:
	go build -o bin/memgo ./cmd/memgo

build-all:
	go build -tags chromadb,qdrant,milvus,neo4j -o bin/memgo ./cmd/memgo

run:
	./scripts/start.sh $(MODE)

run-full:
	MEMGO_EMBEDDING_URL=$(MEMGO_EMBEDDING_URL) \
	MEMGO_EMBEDDING_MODEL=$(MEMGO_EMBEDDING_MODEL) \
	MEMGO_CHAT_MODEL=$(MEMGO_CHAT_MODEL) \
	MEMGO_EMBEDDING_DIMENSIONS=$(MEMGO_EMBEDDING_DIMENSIONS) \
	POSTGRES_PORT=$(POSTGRES_PORT) \
	./scripts/start.sh $(if $(filter memory,$(MODE)),postgres,$(MODE))

e2e:
	BASE_URL=$(BASE_URL) ./scripts/e2e.sh

e2e-bench:
	BASE_URL=$(BASE_URL) CONCURRENCY=$(CONCURRENCY) REQUESTS=$(REQUESTS) ./scripts/bench.sh

simulate:
	BASE_URL=$(BASE_URL) AGENTS=$(AGENTS) MEMORIES_PER_AGENT=$(MEMORIES_PER_AGENT) ./scripts/simulate.sh

llm-up:
	./scripts/setup-llm.sh

helm-lint:
	helm lint deployments/helm/memgo

compose-up:
	POSTGRES_PORT=$(POSTGRES_PORT) docker compose -f deployments/docker/docker-compose.yml up -d --wait postgres

compose-down:
	docker compose -f deployments/docker/docker-compose.yml down
