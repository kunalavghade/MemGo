.PHONY: fmt vet test test-integration test-smoke smoke-up smoke-down build build-all helm-lint compose-up compose-down run e2e e2e-bench

MODE ?= memory
BASE_URL ?= http://localhost:8080
CONCURRENCY ?= 16
REQUESTS ?= 400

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

e2e:
	BASE_URL=$(BASE_URL) ./scripts/e2e.sh

e2e-bench:
	BASE_URL=$(BASE_URL) CONCURRENCY=$(CONCURRENCY) REQUESTS=$(REQUESTS) ./scripts/bench.sh

helm-lint:
	helm lint deployments/helm/memgo

compose-up:
	docker compose -f deployments/docker/docker-compose.yml up -d postgres

compose-down:
	docker compose -f deployments/docker/docker-compose.yml down
