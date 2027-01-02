# go-avatar

HTTP service for uploading images, processing them asynchronously,
and serving the processed result.

## Run locally

Requirements: Docker or Podman with Compose, GNU Make.

```sh
cp .env.example .env
make up
```

The web UI is available at
`http://localhost:3000`
API at `http://localhost:8080`
pgAdmin at `http://localhost:5050`
RabbitMQ management UI at `http://localhost:15672` (`avatar` / `avatar` by default)
Health checks:
    `/healthz` (liveness)
    `/readyz`  (readiness - PostgreSQL / S3 /RabbitMQ)
Prometheus metrics are exposed at `/metrics`

`make` uses `podman compose` by default.

For Docker Compose use:
```sh
make COMPOSE="docker compose" up
```
Useful Make targets:

```sh
make help
make logs
make ps
make restart
make down
make test
make cover
make lint
make web-install
make web-test
make web-build
make helm-lint
make helm-template
```

Local frontend commands:

```sh
make web-install
make web-test
make web-build
```

## Observability

Start the full stack with tracing, metrics, logs, and alerting:

```sh
make up-obs
```

Observability endpoints:

- Jaeger UI — http://localhost:16686 (API → outbox → RabbitMQ → worker is one trace)
- Prometheus UI — http://localhost:9091 (host port `9091` maps to Prometheus `:9090`)
  - API metrics on the host — http://localhost:8080/metrics
  - Worker metrics — `http://worker:9091/metrics` inside the Compose network only (scraped by Prometheus; not published on the host)
  - Additional gauges — `storage_used_bytes`, `db_pool_connections{state="idle|acquired|constructing|total|max"}`, and `rabbitmq_queue_messages{queue="..."}`
- Grafana — http://localhost:3001 (`admin` / `admin`)
  - `Go Avatar / Overview` — HTTP traffic, latency, 429s, uploads, targets and runtime metrics
  - `Go Avatar / Avatar Pipeline` — uploads, processing status/duration, outbox and recent OpenSearch logs
- OpenSearch Dashboards — http://localhost:5601 (`Go Avatar / Logs` dashboard, data view `go-avatar-logs*`, saved search `Go Avatar Errors`)
- OpenSearch — http://localhost:9200 (index `go-avatar-logs`)
- Alertmanager — http://localhost:9093; firing alerts are POSTed to the `alert-webhook` service and printed in `podman compose logs alert-webhook`

Logs are JSON on stdout with `trace_id`/`span_id` and are also shipped via OTLP to the collector and indexed in OpenSearch. The `opensearch-init` service imports the index pattern, visualizations, saved search, and dashboard idempotently. Grafana uses the provisioned `OpenSearch` Elasticsearch-compatible datasource for the recent logs panel. Prometheus rules cover service availability, 5xx ratio, p95 latency, avatar processing errors, and outbox failures.


```sh
curl -sS -c cookies.txt -X POST http://localhost:8080/api/user/register \
  -H 'Content-Type: application/json' \
  -d '{"login":"alice","password":"password123"}'

# If the account already exists, log in instead:
curl -sS -c cookies.txt -X POST http://localhost:8080/api/user/login \
  -H 'Content-Type: application/json' \
  -d '{"login":"alice","password":"password123"}'

curl -sS -b cookies.txt http://localhost:8080/api/user/me
```

Upload an image:

```sh
curl -sS -b cookies.txt -X POST http://localhost:8080/api/avatars \
  -F 'avatar=@photo.png;type=image/png'
```

List, read, download, and delete:

```sh
curl -sS -b cookies.txt http://localhost:8080/api/avatars
curl -sS -b cookies.txt http://localhost:8080/api/avatars/$AVATAR_ID
curl -sS -b cookies.txt http://localhost:8080/api/avatars/$AVATAR_ID/content -o avatar.bin
curl -sS -b cookies.txt http://localhost:8080/api/avatars/$AVATAR_ID/original -o original.bin
curl -sS -b cookies.txt -X DELETE http://localhost:8080/api/avatars/$AVATAR_ID
```

`/content` returns the processed JPEG when ready and falls back to the original while processing. `/original` always returns the original file for the owner and is used by the web UI popup.

Create, open, and revoke a public share link (only available once the avatar is `ready`):

```sh
curl -sS -b cookies.txt -X POST http://localhost:8080/api/avatars/$AVATAR_ID/share
# {"path":"/api/share/avatars/<token>"}

curl -sS http://localhost:8080/api/share/avatars/$SHARE_TOKEN -o shared.jpg
curl -sS -b cookies.txt -X DELETE http://localhost:8080/api/avatars/$AVATAR_ID/share
```

## Configuration

Configuration comes from environment variables, with defaults defined in `internal/config/config.go`
The main variables are:
- `RUN_ADDRESS` — API listen address, default `:8080`.
- `DATABASE_URI` — PostgreSQL connection string.
- `JWT_SECRET`, `JWT_TTL`, `COOKIE_SECURE` — token signing, cookie lifetime, and whether the auth cookie requires HTTPS.
- `S3_ENDPOINT`, `S3_PUBLIC_ENDPOINT`, `S3_ACCESS_KEY`, `S3_SECRET_KEY`, `S3_BUCKET`, `S3_REGION`, `S3_USE_SSL` — object storage.
- `RABBITMQ_URL`, `RABBITMQ_QUEUE` — broker connection and queue name.
- `VALKEY_ADDR`, `VALKEY_PASSWORD` — cache and rate limiter.
- `RATE_LIMIT_RPS`, `RATE_LIMIT_BURST`, `UPLOAD_MAX_BYTES` — request limits.
- `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_EXPORTER_OTLP_INSECURE`, `SERVICE_NAME`, `SERVICE_VERSION`, `ENVIRONMENT` — telemetry (`SERVICE_VERSION` defaults to `dev`)
- `METRICS_ADDR` — worker metrics/health listen address, default `:9091`


## Architecture

See [`docs/architecture.md`](docs/architecture.md) for the component diagram
(Mermaid), scaling, resilience, and observability overview.

## Kubernetes deployment (Helm)

The chart in [`helm/go-avatar`](helm/go-avatar) is self-contained: it deploys
the application (`api`, `worker`, `web`), backing services (PostgreSQL,
Valkey, RustFS, RabbitMQ), and the observability stack (OTel Collector,
Jaeger, OpenSearch, OpenSearch Dashboards, Prometheus, Alertmanager, Grafana).

```sh
helm lint helm/go-avatar
helm template go-avatar helm/go-avatar >/dev/null
helm upgrade --install go-avatar helm/go-avatar --namespace go-avatar --create-namespace --set app.jwtSecret="$(openssl rand -hex 32)"
```


** [ WINDOWS / PODMAN / KIND ] DEBUG ::: **

```sh
helm upgrade --install go-avatar helm/go-avatar --namespace go-avatar --create-namespace --set app.jwtSecret="$(openssl rand -hex 32)" --set app.cookieSecure=true


helm upgrade go-avatar helm/go-avatar -n go-avatar --reuse-values --set-string "valkey.password=qwert123" --set-string "app.valkeyPassword=qwert123"

helm upgrade go-avatar helm/go-avatar -n go-avatar --reuse-values
```

```sh
kubectl get pods -n go-avatar -w
NAME                                               READY   STATUS    RESTARTS        AGE
go-avatar-alert-webhook-547df77f97-cl5qx           1/1     Running   0               34m
go-avatar-alertmanager-56d8d74d67-r9cbh            1/1     Running   0               34m
go-avatar-api-795cddb996-bq5xf                     1/1     Running   0               69s
go-avatar-api-795cddb996-w9fhl                     1/1     Running   5 (2m43s ago)   4m20s
go-avatar-grafana-677687fc54-62bh5                 1/1     Running   0               34m
go-avatar-jaeger-76c7dcb9bc-j7927                  1/1     Running   0               34m
go-avatar-opensearch-0                             1/1     Running   0               34m
go-avatar-opensearch-dashboards-848f4556f8-jtnqr   1/1     Running   0               34m
go-avatar-otel-collector-5f8fdb4f69-kzjpl          1/1     Running   0               34m
go-avatar-postgres-0                               1/1     Running   0               17m
go-avatar-prometheus-0                             1/1     Running   0               34m
go-avatar-rabbitmq-0                               1/1     Running   0               2m47s
go-avatar-rustfs-0                                 1/1     Running   0               17m
go-avatar-valkey-0                                 1/1     Running   0               17m
go-avatar-web-645b9ddd57-7c9cj                     1/1     Running   0               22m
go-avatar-web-645b9ddd57-x2klw                     1/1     Running   0               22m
go-avatar-worker-5bf9d8865b-kssph                  1/1     Running   0               2m12s
go-avatar-worker-5bf9d8865b-p8gzd                  1/1     Running   0               4m19s
```

```sh
kubectl -n go-avatar port-forward svc/go-avatar-web 8080:80
kubectl -n go-avatar port-forward svc/go-avatar-grafana 3000:3000
kubectl -n go-avatar port-forward svc/go-avatar-prometheus 9090:9090
kubectl -n go-avatar port-forward svc/go-avatar-jaeger 16686:16686
kubectl -n go-avatar port-forward svc/go-avatar-opensearch-dashboards 5601:5601
```

```sh
helm upgrade --install traefik traefik/traefik --namespace traefik --create-namespace --set service.spec.type=ClusterIP --set ingressClass.name=traefik --set ingressClass.isDefaultClass=false --wait --timeout 5m
```

```sh
helm upgrade go-avatar helm/go-avatar -n go-avatar --reuse-values --set ingress.className=traefik --set networkPolicy.ingressControllerNamespace=traefik --set app.cookieSecure=false
```

```sh
kubectl get ingressclass
kubectl get ingress -n go-avatar
kubectl get svc -n traefik
```

```sh
kubectl port-forward -n traefik svc/traefik 8080:80
```

Before production use, override all default credentials (`postgres.auth`,
`app.s3AccessKey`/`s3SecretKey`, `rabbitmq.auth`, `grafana` admin password,
`app.jwtSecret`) or point `existingSecret` at a pre-created Secret containing
the same keys. Backing services can be disabled (`postgres.enabled=false` and
`postgres.host=...`, etc.) to use managed services; external `host` values are
required and `postgres.sslMode` controls `sslmode` in `DATABASE_URI`.

What the chart provides:

- **Workloads**: Deployments for `api`, `worker`, `web` and observability
  components; StatefulSets with PVCs for PostgreSQL, Valkey, RustFS, RabbitMQ,
  Prometheus, and OpenSearch. All containers run as non-root; the Go and nginx
  application containers use a read-only root filesystem.
- **Health & availability**: `/healthz` + `/readyz` probes for the API,
  `/healthz` liveness and `/readyz` readiness (consumer connected + PostgreSQL
  reachable) for the worker, topology spread constraints, rolling updates with
  `maxUnavailable: 0`, PodDisruptionBudgets, `preStop` sleep + graceful
  shutdown.
- **Scaling**: HorizontalPodAutoscalers for `api`, `worker`, and `web` on CPU
  and memory utilization; Services load-balance traffic across replicas.
- **Ingress**: routes `/api` to the API service and `/` to the web service,
  with optional TLS.
- **Monitoring**: optional `ServiceMonitor` resources for Prometheus Operator
  (`serviceMonitor.enabled`, off by default because the CRDs may be absent),
  plus Prometheus static scrape config, alerts, Alertmanager, Grafana
  datasources and dashboards provisioned from ConfigMaps.
- **Security**: NetworkPolicies default-deny ingress/egress and allow only
  required paths (ingress controller, API ↔ web, services, OTEL, monitoring);
  credentials live in a Secret; containers drop all capabilities, disallow
  privilege escalation, and run as non-root with `RuntimeDefault` seccomp.
- **Resource management**: requests and limits on every container.

To use an existing Prometheus Operator instead of the bundled Prometheus, set
`observability.enabled=false`, enable `serviceMonitor.enabled=true`, label the
ServiceMonitors for your Prometheus with `serviceMonitor.labels`, and set
`networkPolicy.allowExternalMetricsScrape=true` (or add the scraper namespace
via `networkPolicy.extraIngress`). External OTLP endpoints and Alertmanager
webhooks are permitted by the chart when `app.otlpEndpoint` and
`observability.alertmanager.webhookURL` are set.

## Resilience

- **Circuit breakers** (`internal/resilience`) wrap calls to PostgreSQL, S3,
  Valkey, and RabbitMQ. After repeated failures the circuit opens, calls fail
  fast with `resilience.ErrOpen`, and after `OpenTimeout` a limited half-open
  probe decides whether to close again. Errors are wrapped with the breaker
  name (`circuit breaker postgres: ...`), so sentinel checks with
  `errors.Is(err, resilience.ErrOpen)` work.
- **Graceful shutdown**: `api` stops accepting connections and drains
  in-flight requests on `SIGTERM`; `worker` finishes the current message and
  waits for the consumer loop before exiting; telemetry providers flush and
  shut down with bounded timeouts.
- **Rate limiting**: Valkey-backed token bucket per client IP + route; returns
  HTTP 429 with `Retry-After` and increments `http_requests_total`.
- **Errors**: typed domain errors mapped to JSON error responses; structured
  JSON logs carry `trace_id`/`span_id`.
