# Architecture

The Company Records Service is one Go module with three binaries. Its design is the Company Records Service LLD (`docs/lld/company_records_service.md`; the version is in its header).

## Binaries

| Binary | Runs as | Does |
| :--- | :--- | :--- |
| `cmd/server` | `company-records` Deployment | The HTTP API under `/api/v1` and `/api/v1/internal`, the probes, and metrics on a separate port. The same process runs the platform-events outbox relay under its own pool and the platform-audit delivery under a third pool |
| `cmd/jobs` | One CronJob per job | Runs one named job and exits. `idempotency-prune`, `outbox-prune`, `contact-rehash` and `restore-repair` (LLD §9.1 steps 4 and 5, a Job the restore runbook starts) |
| `cmd/migrate` | The pre-upgrade Job | Applies the platform-events and platform-audit migrations, then the service migrations |

## Layers

The service is one module in the hexagonal layout of LLD §1.3.

```
internal/core/domain/<package>/     entities, access rules, error codes, legal moves
internal/core/port/                 the interfaces the core needs from its adapters
internal/core/service/<package>/    use cases
internal/adapter/inbound/http/      the router, identity, request decoding, problem responses
internal/adapter/outbound/<name>/   PostgreSQL, the key service, the Catalog, the Tender Service client, the event bus, the audit trail, the metrics
```

Dependencies point inward: an adapter depends on ports and the domain, a service on ports and the domain, and the domain on nothing in the project. `cmd/` wires the adapters into the services.

- `internal/core` imports no adapter and no `cmd`.
- An adapter package imports only its own `sqlcgen` package.
- A package of the PostgreSQL adapter, such as `postgres/idempotency`, may depend on the shared PostgreSQL package and the ports.

`.go-arch-lint.yml` enforces these boundaries (`make arch-lint`).

## Shared packages

| Package | Holds |
| :--- | :--- |
| `internal/config` | Every variable per workload (API, jobs, migrate); secrets are read from mounted files |
| `internal/core/domain/errcode` | The error catalogue of LLD §4.11 |
| `internal/core/domain/access` | The caller's roles and department levels, and the rules over them |
| `internal/core/service/write` | The keyed write runner of LLD §4.3: the idempotency claim, replay, takeover and refusal of a reused key |
| `internal/core/domain/library`, `internal/core/service/library` | The content library of LLD §2.4 and §4.8: the item and version rules, the validity windows and the use cases, including the promotion rule the internal route calls. Retire and restore decrypt and re-seal under the new version id, so each calls the key service and holds an idempotency lease; the promotion calls no peer and records its key in its own transaction |
| `internal/core/service/privacy` | The contact erasure and access requests of LLD §2.3 and §4.9. The address is hashed under each key version the lookup holds, the request goes on the audit trail first, and each record is then sealed again without the contact and written in a transaction of its own with its event and audit entry; a record that moved between its read and its lock is read again |
| `internal/core/service/records` | The client match, the records read and the tenant deletion of LLD §4.10 and §9.2. The match compares hashes of the contact lookup and lists at most two active clients. The read pages clients, then vendors, then library versions, each page in one repeatable-read transaction with its restore epoch. The deletion closes the tenant under its write lock and audits it once, then deletes in batches of 1,000 rows per table, the unpublished events in one statement, within 8 seconds and answers 503 while rows are left |
| `internal/core/service/protect` | Sealing and opening of the encrypted objects, and the lookup of the records that hold an address, shared by the privacy requests and the client match |
| `internal/adapter/inbound/http` | The router, the identity middleware, problem responses (RFC 9457), probes and route registration. The internal chain marks a request as a mesh call, so a body error answers 422 there and 400 on a user route. `NotBuilt` lists the operations of the spec not built yet, and is empty |
| `internal/adapter/outbound/postgres` | The pools with the start-up check of each pool's role, the transaction runner (with the repeatable-read snapshot of the records read), the migration runner and the outbox enqueue |
| `internal/adapter/outbound/postgres/tenant` | The tenant closure and the batch deletion under the deletion role. The unpublished events go through platform-events' purge of one tenant. The delete of its dead letters is the one hand-written write to the outbox tables, since the library's discard does not join the caller's transaction |
| `internal/adapter/outbound/transit` | The encryption port over `platform-encryption`: sealing, opening, the keyed contact hash and the latest key version under the tenant erasure key, with the mapping of a library failure to `503 ENCRYPTION_UNAVAILABLE`. `epoch.go` reads the restore epoch entry with its own OpenBao login, because the library has no key-value read |
| `internal/adapter/outbound/audittrail` | The audit entries, built with platform-audit and written in the caller's transaction |
| `cmd/internal/boot`, `cmd/internal/lifecycle` | Start-up, telemetry and the drain-then-stop shutdown |

## Tests

| Tier | Make target | Needs |
| :--- | :--- | :--- |
| Unit | `make test-unit` | Nothing |
| Database | `make test-postgres` | Docker. Starts PostgreSQL through testcontainers |
| End to end | `make test-e2e` | Docker. Builds the three binaries and runs them against PostgreSQL, OpenBao and Floci containers |
| Hurl and Schemathesis | `make hurl`, `make schemathesis` | The blackbox stack of `make blackbox` |

`make ci` runs the full gate, including 95% coverage per package.
