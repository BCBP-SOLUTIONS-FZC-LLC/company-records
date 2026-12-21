# Architecture

The Company Records Service is one Go module with three binaries. Its design is the Company Records Service LLD ([docs/lld/company_records_service.md](../lld/company_records_service.md); the version is in its header). The package layout and its rules are in [ARCHITECTURE.md](../../ARCHITECTURE.md). This page adds the workloads of LLD §7.1 and the pools of LLD §6.1.

## Workloads

| Workload | Kubernetes object | Binary | Service account | Database login | Runs |
| :--- | :--- | :--- | :--- | :--- | :--- |
| API | Deployment `company-records` | `cmd/server` | `company-records` | `cr_app`, plus `cr_relay` and `cr_audit_drainer` on their own pools | User routes under `/api/v1`, mesh routes under `/api/v1/internal` on port 8080, metrics on port 9090, the outbox relay and the audit delivery |
| Idempotency prune | CronJob `company-records-idempotency-prune`, hourly | `cmd/jobs idempotency-prune` | `company-records` | `cr_job` | Deletes expired idempotency keys, 5,000 per run |
| Outbox prune | CronJob `company-records-outbox-prune`, daily 03:00 UTC | `cmd/jobs outbox-prune` | `company-records` | `cr_relay` | Deletes published outbox rows older than 8 days |
| Contact re-hash | CronJob `company-records-contact-rehash`, daily 04:00 UTC | `cmd/jobs contact-rehash` | `company-records` | `cr_job` | Re-hashes contacts under the latest key version |
| Restore repair | Job `company-records-restore-repair` | `cmd/jobs restore-repair` | `company-records` | `cr_app` | Rendered only when `restoreRepair.enabled` is true, with `restoreRepair.restorePoint`; run by the restore runbook. Deletes again the tenants that left after the restore point and re-applies the contact erasures made after it, reading the Tender Service's destruction register and Audit Log |
| Migration | Helm pre-install and pre-upgrade hook Job | `cmd/migrate` | `company-records-migrator` | `cr_migrator` | The platform-events, platform-audit and service migrations |

- Each pool checks at start that its connected role is the role it expects, and the process stops otherwise (LLD §6.1).
- The API refuses to start while `service_state.restore_epoch` is below the epoch entry in the key service (LLD §8.1 item 2).
- The chart is [deploy/helm/company-records](../../deploy/helm/company-records).

## Peers

| Peer | Direction | Used for |
| :--- | :--- | :--- |
| Gateway | Inbound | Every user route, with the identity headers |
| Tender Service | Both | The contract routes and events; the document-version read and, for the restore repair, the destruction register read this service calls |
| Catalog | Outbound | The department read for `TENDER_BD`, `PROCUREMENT` and `CONTRACTS` |
| OpenBao | Outbound | Transit encryption and keyed hashing under the tenant's erasure key, and the restore epoch entry |
| Audit Log | Outbound | Audit entries through platform-audit, and the tenant entry read of the restore repair |
| SNS | Outbound | `companyrecords.events` through the platform-events outbox |

## Layers

```
internal/core/domain/<package>/     entities, access rules, error codes, legal moves
internal/core/port/                 interfaces the core needs
internal/core/service/<package>/    use cases
internal/adapter/inbound/http/      handlers
internal/adapter/outbound/<name>/   adapters, with sqlc output in postgres/<package>/sqlcgen/
```

Dependencies point inward: an adapter depends on ports and the domain, a service on ports and the domain, and the domain on nothing in the project. `cmd/` wires the adapters into the services.

## Routes not built

`NotBuilt` in `internal/adapter/inbound/http/routes.go` lists the operations of `api/openapi.yaml` that have no route yet. The router answers each as an unknown route. A test checks that every spec operation is either built or listed, and that no built route is also listed. The Hurl coverage count and the Schemathesis run take their operations from the same list.

## Shared packages

| Package | Holds |
| :--- | :--- |
| `internal/config` | Every variable per workload; secrets read from mounted files |
| `internal/core/domain/errcode` | The error catalogue of LLD §4.11 |
| `internal/adapter/inbound/http` | The router, the identity checks, problem responses, probes and route registration |
| `internal/adapter/outbound/postgres` | The pools with their role check, the transaction runner, the migrations and the outbox enqueue |
| `cmd/internal/boot`, `cmd/internal/lifecycle` | Start-up, telemetry and the drain-then-stop shutdown |
