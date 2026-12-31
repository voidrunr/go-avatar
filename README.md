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
