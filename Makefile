.PHONY: fmt vet lint test test-all test-java test-docker test-integration test-smoke smoke-up smoke-down build build-all helm-lint helm-template compose-up compose-profile compose-down stack-up stack-down stack-ps stack-logs run run-full e2e e2e-bench simulate llm-up bench-download bench-locomo bench-longmemeval

MODE ?= memory
PROFILE ?= ollama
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
	go vet -tags chromadb,qdrant,milvus,neo4j,pinecone,weaviate ./...

test:
	go test -race -count=1 ./...

test-all: vet test helm-lint helm-template
	PYTHONPATH=pkg/sdk-python python3 -m unittest discover -s pkg/sdk-python/tests -v
	node --test pkg/sdk-ts/*.test.ts
	python3 -m unittest discover -s benchmarks -v

test-java:
	mvn -q -B -f pkg/sdk-java/pom.xml verify

lint:
	golangci-lint run ./...

test-docker: e2e simulate e2e-bench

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
	go build -tags chromadb,qdrant,milvus,neo4j,pinecone,weaviate -o bin/memgo ./cmd/memgo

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

bench-download:
	python3 benchmarks/download.py --dataset all

bench-locomo:
	python3 benchmarks/run_locomo.py --base-url $(BASE_URL) --max-samples 2 --top-k 10

bench-longmemeval:
	python3 benchmarks/run_longmemeval.py --base-url $(BASE_URL) --max-questions 20 --top-k 10

helm-lint:
	helm lint deployments/helm/memgo

helm-template:
	helm template memgo deployments/helm/memgo --set llm.enabled=true --set worker.autoscaling.enabled=true
	helm template memgo deployments/helm/memgo --set worker.autoscaling.queue.enabled=true --set tls.secretName=memgo-tls --set tls.requireClientCert=true

compose-up:
	POSTGRES_PORT=$(POSTGRES_PORT) docker compose -f deployments/docker/docker-compose.yml up -d --wait postgres

compose-profile:
	POSTGRES_PORT=$(POSTGRES_PORT) docker compose -f deployments/docker/docker-compose.yml --profile $(PROFILE) up -d --build

compose-down:
	docker compose -f deployments/docker/docker-compose.yml --profile all down

stack-up:
	POSTGRES_PORT=$(POSTGRES_PORT) \
	MEMGO_EMBEDDING_PROVIDER=$(if $(filter llamacpp,$(PROFILE)),llamacpp,ollama) \
	MEMGO_EMBEDDING_URL=$(if $(filter llamacpp,$(PROFILE)),http://llamacpp:8080,$(if $(filter host-ollama,$(PROFILE)),http://host.docker.internal:11434,http://ollama:11434)) \
	MEMGO_EMBEDDING_MODEL=$(MEMGO_EMBEDDING_MODEL) \
	MEMGO_CHAT_URL=$(if $(filter llamacpp,$(PROFILE)),http://llamacpp-chat:8080,) \
	MEMGO_CHAT_MODEL=$(MEMGO_CHAT_MODEL) \
	MEMGO_EMBEDDING_DIMENSIONS=$(MEMGO_EMBEDDING_DIMENSIONS) \
	docker compose -f deployments/docker/docker-compose.yml $(if $(filter host-ollama,$(PROFILE)),,--profile $(PROFILE)) up -d --build
	until curl -sf $(BASE_URL)/healthz >/dev/null; do sleep 1; done
	@if [ "$(PROFILE)" = "ollama" ] || [ "$(PROFILE)" = "all" ]; then \
		docker compose -f deployments/docker/docker-compose.yml --profile $(PROFILE) wait ollama-init; \
	fi

stack-down:
	docker compose -f deployments/docker/docker-compose.yml --profile all down

stack-ps:
	docker compose -f deployments/docker/docker-compose.yml --profile all ps

stack-logs:
	docker compose -f deployments/docker/docker-compose.yml --profile all logs -f --tail=100
