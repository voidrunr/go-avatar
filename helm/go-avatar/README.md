# go-avatar Helm chart

Deploys go-avatar (api, worker, web), its backing services (PostgreSQL,
Valkey, RustFS, RabbitMQ), and an optional observability stack (OTel Collector,
Jaeger, OpenSearch, OpenSearch Dashboards, Prometheus, Alertmanager, Grafana).

## Install

```sh
helm upgrade --install go-avatar . \
  --namespace go-avatar --create-namespace \
  --set app.jwtSecret="$(openssl rand -hex 32)" \
  --set app.cookieSecure=true \
  --set ingress.hosts[0].host=avatar.example.com
```

Build and push the application images from the repository `Dockerfile`
(`api`, `worker`, `web` targets) and set `api.image.repository`,
`worker.image.repository`, `web.image.repository` (and tags) accordingly.

To use a pre-created Secret instead of one managed by the chart, set
`existingSecret` to its name. The Secret must contain the same keys the chart
renders by default:

`DATABASE_URI`, `JWT_SECRET`, `S3_ACCESS_KEY`, `S3_SECRET_KEY`,
`VALKEY_PASSWORD`, `RABBITMQ_URL`, `POSTGRES_USER`, `POSTGRES_PASSWORD`,
`POSTGRES_DB`, `RABBITMQ_USER`, `RABBITMQ_PASSWORD`, `GRAFANA_ADMIN_USER`,
`GRAFANA_ADMIN_PASSWORD`.

## Key values

| Value | Default | Description |
| --- | --- | --- |
| `app.jwtSecret` | `change-me-in-production` | JWT signing key (Secret) |
| `app.cookieSecure` | `true` | Secure auth cookies |
| `app.rateLimitRPS` / `rateLimitBurst` | `10` / `20` | Per-IP token bucket |
| `app.s3UseSSL` | `false` | Use `https://` in the S3 endpoint and client |
| `app.otlpEndpoint` | `""` | Override OTLP endpoint (also opens egress for 4317/4318/443) |
| `existingSecret` | `""` | Use an existing Secret instead of creating one |
| `ingress.enabled` | `true` | Create Ingress for `/api` and `/` |
| `ingress.hosts[0].host` | `avatar.local` | Public hostname |
| `autoscaling.{api,worker,web}.enabled` | `true` | Create HPAs |
| `serviceMonitor.enabled` | `false` | Create Prometheus Operator ServiceMonitors (requires CRD) |
| `serviceMonitor.labels` | `{}` | Extra labels required by your Prometheus |
| `networkPolicy.enabled` | `true` | Create default-deny + allow NetworkPolicies |
| `networkPolicy.allowExternalMetricsScrape` | `false` | Allow metrics scrapes from outside the release |
| `networkPolicy.extraIngress` / `extraEgress` | `[]` | Extra raw rules appended to api/worker/web policies |
| `podDisruptionBudget.enabled` | `true` | Create PDBs for api/worker/web |
| `postgres.enabled` | `true` | Deploy in-cluster PostgreSQL (else set `postgres.host`) |
| `postgres.sslMode` | `disable` | `sslmode` used in `DATABASE_URI` |
| `valkey.enabled` | `true` | Deploy in-cluster Valkey (else set `valkey.host`) |
| `rustfs.enabled` | `true` | Deploy in-cluster RustFS (else set `rustfs.host`) |
| `rabbitmq.enabled` | `true` | Deploy in-cluster RabbitMQ (else set `rabbitmq.host`) |
| `observability.enabled` | `true` | Deploy the full observability stack |
| `observability.alertmanager.webhookURL` | `""` | External Alertmanager webhook (also opens egress 80/443) |

When a backing service is disabled, its `host` value is required; keep the
matching `port` (and `postgres.sslMode`) set for that external service.

See `values.yaml` for the complete list, including resource requests/limits,
storage sizes and image overrides.

## Security notes

- All application pods run as non-root (`runAsNonRoot: true`), use
  `RuntimeDefault` seccomp, drop all Linux capabilities, and run with a
  read-only root filesystem.
- The chart renders credentials into a Kubernetes Secret unless
  `existingSecret` is set. For production, replace default passwords and
  rotate them; the Secret template is a convenient starting point, not a
  secret manager.
- The Valkey password is passed to Valkey through the `VALKEY_PASSWORD`
  environment variable and is not written into the Valkey ConfigMap.
- ConfigMap and Secret checksums are stamped into pod templates so changes
  roll workloads automatically.
- NetworkPolicies default-deny ingress and egress for all chart pods and allow
  only DNS plus the connections required by the architecture. If your ingress
  controller runs in a different namespace than `ingress-nginx`, set
  `networkPolicy.ingressControllerNamespace`. External OTLP endpoints,
  Alertmanager webhooks and metrics scrapers are allowed via the dedicated
  values and `networkPolicy.extraIngress`/`extraEgress`.

## Monitoring

- The bundled Prometheus (when `observability.enabled` is true) scrapes
  `go-avatar-api`, `go-avatar-worker` and `otel-collector` jobs, loads rules
  from `files/alerts.yml`, and alerts Alertmanager, which forwards to the
  bundled `alert-webhook` service (or `observability.alertmanager.webhookURL`).
- `ServiceMonitor` resources are disabled by default because they require the
  Prometheus Operator CRDs. Enable them with `serviceMonitor.enabled=true` and
  add your Prometheus selector labels via `serviceMonitor.labels` (for example
  `release: kube-prometheus-stack`).
- To replace the bundled Prometheus with an external Prometheus Operator:

  ```sh
  --set observability.enabled=false \
  --set serviceMonitor.enabled=true \
  --set serviceMonitor.labels.release=kube-prometheus-stack \
  --set networkPolicy.allowExternalMetricsScrape=true
  ```

  Alternatively keep the bundled stack and add the external scraper through
  `networkPolicy.extraIngress` instead of opening the metrics ports globally.
- Grafana is provisioned with Prometheus/Jaeger/OpenSearch datasources and the
  `Go Avatar / Overview` and `Go Avatar / Avatar Pipeline` dashboards from
  `files/dashboards/`.

## Health checks

- API: liveness `/healthz`, readiness `/readyz` (PostgreSQL, S3, RabbitMQ) on
  port 8080.
- Worker: liveness `/healthz` on the metrics port 9091; readiness `/readyz`
  checks that the RabbitMQ consumer is connected and PostgreSQL responds.
- Web: liveness/readiness `/` on port 8080.
