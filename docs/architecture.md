# go-avatar architecture

go-avatar is an HTTP service for uploading images, processing them asynchronously, and serving the result. The browser talks to the nginx web tier, which proxies `/api/` to the Go API. The API stores metadata in PostgreSQL, objects in S3-compatible storage, rate-limit state in Valkey, and writes an outbox event in the same transaction as the avatar metadata. A background outbox publisher sends the event to RabbitMQ; the worker consumes it, processes the image, uploads the processed derivative to S3, and updates the avatar status. Telemetry is exported over OTLP to the collector, which sends traces to Jaeger, logs to OpenSearch, and exposes collected metrics on its Prometheus exporter endpoint. Prometheus scrapes the API and worker `/metrics` endpoints directly as well as the collector's exporter; Grafana reads Prometheus/OpenSearch/Jaeger.

```mermaid
flowchart LR
    user([Browser]) -->|HTTP :80/:443| ingress[Ingress]

    subgraph app["go-avatar pods"]
        web[web / nginx]
        api[api / Go]
        worker[worker / Go]
    end

    ingress --> web
    ingress -->|/api| api
    web -->|proxy /api/| api

    api -->|SQL| pg[(PostgreSQL)]
    api -->|S3 API| s3[(RustFS / S3)]
    api -->|cache + rate limit| valkey[(Valkey)]
    api -->|outbox publisher| rabbit[(RabbitMQ)]
    rabbit -->|avatar.uploaded| worker
    worker -->|SQL| pg
    worker -->|S3 API| s3
    worker -->|retry / DLQ| rabbit

    api -->|OTLP traces/logs/metrics| otel[OTel Collector]
    worker -->|OTLP traces/logs/metrics| otel
    otel -->|traces| jaeger[Jaeger]
    otel -->|logs| os[(OpenSearch)]
    otel -->|Prometheus exporter :9090| prom[Prometheus]
    prom -.->|scrape /metrics| api
    prom -.->|scrape /metrics| worker
    prom -.->|scrape :9090| otel
    prom -->|alerts| am[Alertmanager]
    am --> webhook[alert-webhook]
    grafana[Grafana] -->|dashboards| prom
    grafana -->|logs| os
    grafana -->|traces| jaeger
```

## Scaling and availability

- The `api`, `worker`, and `web` Deployments run multiple replicas behind ClusterIP Services. `api` is stateless apart from PostgreSQL/S3/RabbitMQ/Valkey; `worker` relies on RabbitMQ consumer acknowledgements and idempotency (`processed_events` table); `web` serves static assets and proxies `/api/`.
- HorizontalPodAutoscalers scale `api`, `worker`, and `web` on CPU/memory utilization.
- PodDisruptionBudgets keep at least one replica available during voluntary disruptions; topology spread constraints keep replicas on different nodes.
- Both Go binaries handle `SIGTERM`/`SIGINT` with `signal.NotifyContext`, stop accepting new requests, drain in-flight requests (`http.Server.Shutdown`), and wait for background loops/consumer shutdown. Kubernetes `terminationGracePeriodSeconds` plus a `preStop` sleep gives the load balancer time to remove the pod from endpoints.
- Health endpoints: API `/healthz` (liveness) and `/readyz` (readiness — PostgreSQL, S3, RabbitMQ); worker `/healthz` (liveness) and `/readyz` (readiness — RabbitMQ consumer connected and PostgreSQL reachable) on the metrics port.

## Resilience

- Circuit breakers wrap calls to PostgreSQL, S3, Valkey, and RabbitMQ (`internal/resilience`): repeated failures open the circuit, fast-fail during `OpenTimeout`, and allow a limited half-open probe before closing. Caller-driven cancellation releases the probe slot without counting as a dependency failure, and PostgreSQL classifies SQLSTATEs so constraint/syntax/user errors do not open the breaker. `WithinTx` takes a single permit for the whole transaction.
- The RabbitMQ probe RPC is context-bound and closes the underlying connection on cancellation.
- The outbox pattern guarantees at-least-once event delivery with exponential backoff and a dead-letter/retry queue topology.
- Rate limiting is a Valkey-backed token bucket per client IP + route (HTTP 429 + `Retry-After`).
- Graceful shutdown and typed error handling (`errors.Is` sentinels, JSON error responses, structured logs) are used across HTTP and background paths.

## Observability

- **Metrics**: API `/metrics` on `:8080`; worker `/metrics` on `:9091`; OTLP metrics collected by the collector are exposed on `:9090`. Prometheus scrapes all three via the chart's built-in static config, or via `ServiceMonitor` resources when `serviceMonitor.enabled` is set (Prometheus Operator CRDs required).
- **Dashboards**: Grafana dashboards `Go Avatar / Overview` and `Go Avatar / Avatar Pipeline` are provisioned from ConfigMaps.
- **Traces/logs**: API and worker export OTLP to the collector; Jaeger stores traces, OpenSearch stores structured JSON logs with `trace_id`/`span_id`, Grafana provides log/trace views.
- **Alerts**: Prometheus rules cover service down, HTTP 5xx ratio, p95 latency, processing errors, and outbox failures; Alertmanager routes to the webhook receiver.

## Kubernetes deployment

The Helm chart lives in `helm/go-avatar`. It deploys the application (api, worker, web), backing services (PostgreSQL, Valkey, RustFS, RabbitMQ), and the observability stack (OTel Collector, Jaeger, OpenSearch, Prometheus, Alertmanager, Grafana), with Ingress, HPA, PDB, ServiceMonitor, NetworkPolicies, Secrets, non-root security contexts, and resource requests/limits. See `helm/go-avatar/README.md` and the root `README.md` for install and configuration details.
