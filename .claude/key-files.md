# Key Files

The files that carry the critical logic of `company-records`. [ARCHITECTURE.md](../ARCHITECTURE.md) has the layer model and the boundaries.

- **`cmd/server/main.go`**: the API composition root. The router on `HTTP_PORT`, metrics on `METRICS_PORT`, the three pools, the drain-then-stop shutdown. **`startup.go`** refuses to start behind the restore epoch. **`events.go`**: the outbox relay, with the registry version of every produced event type resolved at start.
- **`cmd/jobs/main.go`**: the job table, one run per invocation. **`prune.go`**: `idempotency-prune` and `outbox-prune`.
- **`cmd/migrate/main.go`**: the migration Job. It applies the platform-events and platform-audit migrations, then the service migrations.
- **`cmd/internal/boot/boot.go`**: configuration load, the logger, telemetry and the HTTP library's configuration. **`cmd/internal/lifecycle/`**: start and graceful stop.
- **`internal/config/`**: every variable per workload (`config.go`), the environment reader (`env.go`) and the secret files (`secret.go`).
- **`internal/adapter/inbound/http/router.go`**: the observability and protected chains, the probes and route registration. **`routes.go`**: the route type, `BuiltRoutes()` and `NotBuilt`, the operations of the spec not built yet. **`identity.go`**: the user and mesh caller identity checks, fresh authentication and the tenant setting bound to the request context. **`request.go`**: body decoding, the `Idempotency-Key` and paging limits. **`problem.go`**: problem responses. **`health.go`**: `/healthz` and `/readyz`.
- **`internal/core/domain/errcode/`**: the error catalogue of LLD §4.11. **`access/`**: roles and department levels. **`identity/`**: the verified caller. **`idempotency/`**: the idempotency record.
- **`internal/core/port/`**: the shared interfaces. `store.go` holds `Transactor` and `IdempotencyStore`; `events.go` holds `Outbox`; `audit.go` the audit trail; `crypto.go` the key service; `departments.go` the Catalog read.
- **`internal/core/service/write/write.go`**: the keyed write runner: the idempotency claim, replay, takeover and refusal of a reused key.
- **`internal/adapter/outbound/postgres/pool.go`**: every pool, built with `pgcommon.NewPool` and checked for its role. **`tx.go`**: the transaction runner with the retry settings. **`migrate.go`**: the migration runner. **`outbox.go`**: the outbox enqueue. **`idempotency/`**: the `Idempotency-Key` store, with its `sqlcgen/` from `make sqlc`.
- **`internal/adapter/outbound/audittrail/audittrail.go`**: audit entries built with platform-audit. **`transit/`**: the key service client (`keys.go`), the restore epoch entry (`epoch.go`). **`catalog/departments.go`**: the Catalog department read. **`peer/client.go`**: the shared peer client. **`eventbus/`**: the registry lookup and the embedded event schemas. **`metrics/metrics.go`**: the service collectors and the Pushgateway push.
- **`db/migrations/000001_initial.up.sql`**: the tables of LLD §3, triggers, roles, forced row-level security and the claim functions. **`db/queries/<package>/`**: the sqlc queries.
- **`api/openapi.yaml`**, **`api/asyncapi.yaml`**, **`api/embed.go`**: the contracts and their embedding for the parity tests.
- **`deploy/helm/company-records/`**: the chart; `files/company_records_alerts.yaml` and `files/company_records_alerts_test.yaml` are the alert rules.
- **`.github/scripts/check-*.sh`**: the guard scans CI runs: platform libraries, test rules, `go.mod`, doc headings and image pins. **`.claude/hooks/guard-invariants.sh`** blocks the same violations at edit time, apart from the test-file layout and host-clock rules.
- **`test/postgres/`**: schema, role, row-level security, outbox, audit and pool tests.
- **`test/e2e/`**: the end-to-end harness (`main_e2e_test.go` builds the binaries and starts the containers, `harness_e2e_test.go` runs the processes and sends requests, `fakes_e2e_test.go` stands in for the peers) and the startup and prune flows.
- **`scripts/blackbox.sh`**: the blackbox stack that `test/hurl` and `test/schemathesis` call; **`test/stubs/`** holds its WireMock mappings. **`test/hurl/run.sh`** and **`coverage.py`** run the suite and count built operations; **`test/schemathesis/run.sh`** runs the built operations plus the probes in `probes.yaml`.
