# company-records

The Company Records Service holds a tenant's clients, vendors and company content library: versioned library items with archive and restore, contact privacy and the expiry work list. It serves the routes that maintain them, announces every change on `companyrecords.events` through the platform-events outbox, writes its own audit trail through platform-audit, and answers the Tender Service's mesh-only calls. Its design is the Company Records Service LLD in [docs/lld/company_records_service.md](docs/lld/company_records_service.md).

## Status

The skeleton is built: configuration, the schema and its roles, the idempotency store, the outbox relay, the audit delivery, the key service client, the Catalog and Tender Service clients, the HTTP router with its identity checks and problem responses, the three binaries, the chart and the CI.

Every operation of `api/openapi.yaml` is built: the client register, the trade list, the vendor register, the content library with its expiry work list, the two contact privacy routes and the four mesh operations of the Tender Service (promotion of an approved answer, client match, records read and tenant deletion). `NotBuilt` in [internal/adapter/inbound/http/routes.go](internal/adapter/inbound/http/routes.go) is empty. An operation added to the spec answers `404 ROUTE_NOT_FOUND` until its route is registered, and the parity test fails until it is routed or listed there. The Hurl suite and Schemathesis read the list, so a route comes under test without another edit.

The `jobs` binary runs `idempotency-prune`, `outbox-prune`, `contact-rehash` and `restore-repair`. The restore repair deletes again the tenants that left after a restore point and re-applies the contact erasures made after it (LLD §9.1 steps 4 and 5). It reads `RESTORE_POINT` (an RFC 3339 time), the Tender Service's destruction register and Audit Log. The chart renders its Job only when `restoreRepair.enabled` is true, which it is not by default, with `restoreRepair.restorePoint`; the restore runbook runs it.

## Quick start

```sh
make setup       # .env from .env-example, and the git hooks
make docker-up   # PostgreSQL, PgBouncer, Floci, OpenBao and the Pushgateway
make dev-secrets # secret files under .secrets/
make run         # migrate, then start the API
```

`/healthz` answers on `HTTP_PORT` (8081 locally), `/readyz` reports the database and, for information only, OpenBao, the Catalog and the Tender Service, and `/metrics` is on `METRICS_PORT`. `make help` lists every target.

## Private module access

The platform libraries are private modules of the organisation. Set `GOPRIVATE=github.com/BCBP-SOLUTIONS-FZC-LLC/*` and give git a token with read access to the organisation's repositories. `make image` reads the token from `GO_PRIVATE_TOKEN` or from `gh auth token`.

## Binaries

| Binary | Command | Role |
| :--- | :--- | :--- |
| `cmd/server` | `server` | The API on `HTTP_PORT` and the metrics on `METRICS_PORT`. The same process runs the outbox relay and the audit delivery, each on its own pool |
| `cmd/jobs` | `jobs <name>` | One run of a CronJob or of the restore repair Job: `idempotency-prune`, `outbox-prune`, `contact-rehash` or `restore-repair`. It exits `2` for an unknown name |
| `cmd/migrate` | `migrate` | The platform-events, platform-audit and service migrations, over a direct database connection |

## Project layout

| Path | Holds |
| :--- | :--- |
| `api/` | `openapi.yaml`, `asyncapi.yaml` and their embedding for the parity tests |
| `cmd/` | The three binaries; `cmd/internal/boot` is the shared start-up and telemetry, `cmd/internal/lifecycle` the start and graceful stop |
| `internal/config/` | Every variable per workload, and the secret files |
| `internal/core/` | The domain, the ports and the write service; imports no adapter |
| `internal/adapter/inbound/http/` | The router, the identity checks, request decoding and problem responses |
| `internal/adapter/outbound/` | PostgreSQL, the key service, the Catalog, the Tender Service peer client, the event bus, the audit trail and the metrics |
| `db/` | `migrations/` and the sqlc `queries/` |
| `deploy/helm/company-records/` | The chart, with the alert rules under `files/` |
| `test/` | `postgres/`, `e2e/`, `hurl/`, `schemathesis/` and the WireMock `stubs/` |
| `scripts/` | The local stack, the blackbox stack and the secret generation |
| `docs/` | The LLD, the architecture notes, the observability notes and the runbooks |

## Configuration

Every variable is read in `internal/config` and listed with a local value in `.env-example`. A secret is a file named by a `*_FILE` variable.

| Group | Variables |
| :--- | :--- |
| Process | `APP_ENV`, `SERVICE_NAME`, `OBSERVABILITY_DOMAIN`, `HTTP_PORT`, `METRICS_PORT`, `LOG_LEVEL`, `SHUTDOWN_GRACE`, `FRESH_AUTH_MAX_AGE_SECONDS` |
| Telemetry | `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_TRACES_SAMPLER_ARG`, `PROMETHEUS_PUSHGATEWAY_URL` |
| Database | `DATABASE_URL_FILE`, `OUTBOX_RELAY_DATABASE_URL_FILE`, `AUDIT_DATABASE_URL_FILE`, `JOB_DATABASE_URL_FILE`, `MIGRATION_DATABASE_URL_FILE`, `PG_BOUNCER_MODE` |
| Events | `COMPANY_RECORDS_EVENTS_TOPIC_ARN`, `SCHEMA_REGISTRY_NAME`, `AWS_REGION` |
| Key service | `OPENBAO_ADDR`, `OPENBAO_CA_FILE`, `OPENBAO_AUTH_ROLE`, `OPENBAO_TOKEN_FILE`, `TRANSIT_MOUNT`, `TRANSIT_ERASURE_KEY_TEMPLATE`, `ENCRYPTION_TRANSIT_TIMEOUT`, `ENCRYPTION_TRANSIT_RETRIES`, `ENCRYPTION_PROBE_TENANT_ID`, `OPENBAO_EPOCH_KV_MOUNT`, `OPENBAO_EPOCH_KV_PATH`. The first nine are read by `platform-encryption`; a plain `OPENBAO_ADDR`, a missing `OPENBAO_CA_FILE` and `OPENBAO_TOKEN_FILE` are accepted only with `APP_ENV=local` |
| Peers | `TENDER_BASE_URL`, `CATALOG_BASE_URL`, `AUDIT_LOG_BASE_URL` |
| Mesh callers | `CALLER_GATEWAY`, `CALLER_TENDER_SERVICE`, `CALLER_TENDER_DEPARTURE`, `CALLER_METRICS_SCRAPER`, each a principal such as `cluster.local/ns/tender-app/sa/tender-service` |
| Jobs | `JOB_INTERVAL_SECONDS`, `JOB_STALE_AFTER_SECONDS` |

The API needs the database, relay, audit, key service, peer and caller variables. A job needs `JOB_DATABASE_URL_FILE` and `OUTBOX_RELAY_DATABASE_URL_FILE` and the telemetry variables. `migrate` needs `MIGRATION_DATABASE_URL_FILE`.

## Local stack

`docker-compose.yml` starts PostgreSQL (5443), PgBouncer (6443), Floci (4569, SNS, SQS and the Glue schema registry), OpenBao (8203, dev mode, with the transit engine, a derived key for the local test tenant and the restore epoch entry set by `openbao-init`; run the service with `APP_ENV=local`) and the Pushgateway (9093). Floci's init hook creates the `companyrecords-events` topic and registers the event schemas. Every image is pinned by tag and digest in `.docker-digests`.

## Testing

| Tier | Command | Needs | Covers |
| :--- | :--- | :--- | :--- |
| Unit | `make test-unit` | Nothing | Every package beside its source file |
| Database | `make test-postgres` | Docker | Schema, roles, row-level security, triggers, the outbox, the audit trail and the pools |
| End to end | `make test-e2e` | Docker | The built `server`, `jobs` and `migrate` binaries against PostgreSQL, OpenBao and Floci, with the peers as fakes |
| Hurl | `make hurl` | The blackbox stack | Probes, a request with no identity and an unknown route today; each built route's main path and refusals |
| Schemathesis | `make schemathesis` | The blackbox stack | The probe routes today; the built operations of `api/openapi.yaml` |
| Stability | `make test-stable` | Docker | The tests changed since `origin/main`, five times, `-race` on unit packages |

`make blackbox` starts the stack: the compose dependencies on their own ports (HTTP 38080, metrics 39090, PostgreSQL 35443, PgBouncer 36443, Floci 34569, OpenBao 38203, Pushgateway 39093, WireMock 38089), WireMock for the Tender Service, the Catalog and Audit Log from `test/stubs`, and the server binary on the host. `make blackbox-down` stops it. `make hurl-coverage` counts the built operations the Hurl suite calls.

`make ci` is the CI gate. `make ci-local` adds the end-to-end tier, Hurl, Schemathesis, the metrics lint, the chart check, the schema validation and the image scan and smoke test.

## Image and chart

The Dockerfile builds the three binaries into a distroless static image. `make image` builds it, `make image-scan` runs Trivy and `make image-smoke` checks its size and that each binary starts. The chart is `deploy/helm/company-records`; its values are the values of LLD §8.1 plus the additions named in the chart's `values.yaml`. `make helm-check` lints it for dev, staging and prod and validates the rendered manifests.

## CI

`.github/workflows/ci.yml` calls `validate-test.yml`, `validate-quality.yml` and `validate-dependencies.yml`. `release.yml` publishes a tagged image. `schema-registry.yml` registers the event schemas when they change on `main`. The required checks and the dependency scan are the same set as the Tender Service's.

## Further reading

[ARCHITECTURE.md](ARCHITECTURE.md), [CONTRIBUTING.md](CONTRIBUTING.md), [VERSIONING.md](VERSIONING.md), [docs/runbooks.md](docs/runbooks.md) and [docs/observability/README.md](docs/observability/README.md).
