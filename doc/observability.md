# Observability

## Metrics

`GET /metrics` serves Prometheus metrics. Set `MEMGO_METRICS_ADDR=:9102` to serve them on a separate port as well, which is how `worker` processes expose theirs.

| Metric | Meaning |
|---|---|
| `memgo_http_requests_total{route,status}` | Requests |
| `memgo_http_request_duration_ms` | Request time histogram |
| `memgo_search_degraded_total` | Stores that failed or timed out during a search |
| `memgo_tasks_total{queue,outcome}` | Task attempts: `completed`, `retried`, `failed`, `interrupted` |
| `memgo_task_duration_ms{queue}` | Task time histogram |
| `memgo_queue_tasks{queue,status}` | Unfinished tasks. Every process reports the same database, so use `max`, not `sum`, across instances |
| `memgo_matching_waiters{queue}` | Workers waiting for a task |

## Traces

Set `OTEL_EXPORTER_OTLP_ENDPOINT` to export OpenTelemetry traces over OTLP/HTTP. The standard `OTEL_*` variables work, including `OTEL_TRACES_SAMPLER` and `OTEL_SERVICE_NAME`. A trace covers the request and the background tasks it caused, even when another process runs them.

## Local dashboard

```bash
OTEL_EXPORTER_OTLP_ENDPOINT=http://jaeger:4318 make compose-profile PROFILE=observability
```

Grafana is on `localhost:3000`, Prometheus on `localhost:9091` and Jaeger on `localhost:16686`. To use your own Grafana, import `deployments/observability/grafana/dashboards/memgo.json`.

## Scaling workers on queue depth

With [KEDA](https://keda.sh) installed, the Helm chart can scale workers on the backlog instead of CPU:

```bash
helm install memgo deployments/helm/memgo --set worker.autoscaling.queue.enabled=true
```

KEDA reads the backlog from Postgres using `DATABASE_URL` in the chart's secret. `tasksPerReplica` sets how many open tasks one worker should handle.
