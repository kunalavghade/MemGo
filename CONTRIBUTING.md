# Contributing to MemGo

Bug fixes, drivers, SDKs, docs and benchmarks are all welcome. For anything large, open an issue first so we can agree on the shape.

New to the project? [How MemGo works](doc/design/README.md) explains every part with diagrams.

## Set up

You need Go 1.25. Docker is only needed for the Postgres tests.

```bash
make run MODE=memory
make test
```

| Command | Checks |
|---|---|
| `make test` | Unit tests with the race detector |
| `make lint` | `golangci-lint` with the rules in `.golangci.yml` |
| `make compose-up test-integration` | Queries against a real Postgres |
| `./memgo.sh test` | The whole system in Docker, with local models and forced crashes |
| `make test-all` | Vet, unit tests, SDKs and Helm |
| `make test-java` | Java SDK, needs Maven and Java 17 |

## Where things live

| You want to change | Look in |
|---|---|
| A command or start-up | `cmd/memgo`: one file per command (`start`, `backfill`, `repair`, `mcp`) |
| An HTTP endpoint | `internal/frontend`: one file per resource, routes in `server.go` |
| Who may do what | `internal/auth`, and `internal/frontend/scope.go` |
| Background work | `internal/worker` |
| A setting | `internal/config` |
| A database | `internal/storage` |
| Metrics or tracing | `internal/metrics`, `internal/telemetry` |

Requests flow `frontend` → `history` and `matching` → `storage`. Dependencies point the same way: `storage` never imports `frontend`.

## Add a vector or graph driver

1. Create `internal/storage/vector/<name>/` and implement `storage.VectorStore`, or `storage.GraphStore` under `graph/`.
2. Register it in `register.go`, following a neighbouring driver.
3. Add `cmd/memgo/drivers_<name>.go` with a build tag, so nobody pays for a driver they do not use.
4. Add its settings to `internal/config`, and pass them on in `cmd/memgo/runtime.go`.
5. Add unit tests with a fake HTTP server, and an `integration_test.go` that passes the driver to `storagetest.RunVectorStore`. Mocks alone have hidden real bugs here.
6. Add the database to `docker-compose.smoke.yml`, `scripts/live-db.sh` and the `databases` job in `ci.yml`, so it is tested for real on every pull request.

Always filter by tenant, and never paste a filter key or value into a query as raw text.

## Add an embedding provider

Implement `llm.Embedder` in `internal/llm` and register it in `newDefaultRegistry`.

## Rules

- One concern per pull request, with a test that fails without your change.
- Clear names instead of comments. The Go code has no comments apart from build directives.
- Never edit a migration that has been released. Add the next numbered file.
- A new setting goes into `internal/config`, the Compose file and `doc/api.md` together.
- Errors keep their cause (`%w`), and everything that can hang has a timeout.

Report security problems privately: see [SECURITY.md](SECURITY.md). Everyone taking part follows the [code of conduct](CODE_OF_CONDUCT.md).
