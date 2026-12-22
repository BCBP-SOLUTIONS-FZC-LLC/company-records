# Runbooks

This index holds one section per runbook anchor of the alerts in `deploy/helm/company-records/files/company_records_alerts.yaml`, and the restore runbook of LLD §9.1. Every alert carries a `runbook_url` that names one of these anchors. Severity `page` pages the on-call engineer, and `ticket` opens a ticket (LLD §7.4).

## Anchor index

| Anchor | Alerts |
| :--- | :--- |
| [`availability`](#availability) | `CompanyRecordsAvailabilityFastBurn`, `CompanyRecordsAvailabilitySlowBurn` |
| [`latency`](#latency) | `CompanyRecordsReadLatencyFastBurn`, `CompanyRecordsReadLatencySlowBurn`, `CompanyRecordsWriteLatencyFastBurn`, `CompanyRecordsWriteLatencySlowBurn` |
| [`tenancy-violation`](#tenancy-violation) | `CompanyRecordsCrossTenantViolation` |
| [`key-store`](#key-store) | `CompanyRecordsKeyStoreUnavailable` |
| [`erasure-key-missing`](#erasure-key-missing) | `CompanyRecordsErasureKeyMissing` |
| [`catalog-code`](#catalog-code) | `CompanyRecordsCatalogCodeMissing` |
| [`peer-identity`](#peer-identity) | `CompanyRecordsPeerIdentityRefused` |
| [`document-check`](#document-check) | `CompanyRecordsDocumentCheckDegraded` |
| [`outbox-stuck`](#outbox-stuck) | `CompanyRecordsOutboxStuck` |
| [`audit-delivery`](#audit-delivery) | `CompanyRecordsAuditDeliveryStuck` |
| [`contact-rehash`](#contact-rehash) | `CompanyRecordsContactRehashBehind` |
| [`job-stale`](#job-stale) | `CompanyRecordsJobStale`, `CompanyRecordsJobNeverSucceeded`, `CompanyRecordsCronJobRunFailed` |
| [`pod-restarting`](#pod-restarting) | `CompanyRecordsPodRestarting` |
| [`restore`](#restore) | Run by an operator after a database restore; no alert |

## Availability

Over 30 days, 99.9 percent of user and mesh requests answer without a `5xx`. The fast burn pages at 14.4 times the budget over 1 hour and 5 minutes, the slow burn opens a ticket at 6 times over 6 hours and 30 minutes.

1. Open the service dashboard and split `platform_http_requests_total` by `route` and `status_class`. One route points at a handler, every route at a dependency.
2. Check the database: `platform_db_pool_acquire_duration_seconds` and `platform_db_pool_empty_acquires_total` for pool saturation, and the database's own load. A statement timeout answers `503 SERVICE_UNAVAILABLE`.
3. Check OpenBao with the [`key-store`](#key-store) steps. A read that decrypts answers `503 ENCRYPTION_UNAVAILABLE` while it is down.
4. Check for a deploy in the last hour and roll it back when the errors start with it.

## Latency

99 percent of user reads answer within 300 ms and 99 percent of writes within 1 s.

1. Split `platform_http_request_duration_seconds` by `route` to find the slow operations.
2. For reads, look at slow statements (`platform_db_slow_queries_total`) and the database load.
3. For writes, look at `platform_dependency_request_seconds{dependency="tender-service"}`: the document check is part of a write's budget. Then look at OpenBao calls, which every encrypting write makes.

## Tenancy violation

Row-level security refused an access in the last 5 minutes. Treat it as a security incident.

1. Page the security on-call and keep the pods running so the logs stay.
2. Find the request: the log line carries the tenant, the route and the trace id. Find which tenant the request named and which the policy refused.
3. Check whether a recent deploy changed the identity middleware or a query. Roll it back when it did.
4. Record the finding with the incident.

## Key store

More than half of the calls to OpenBao failed for 5 minutes.

1. Check OpenBao's health and its seal state.
2. Check the Kubernetes auth role (`openbao.authRole`) and that the service account token is accepted.
3. Escalate to the platform team. Reads that decrypt nothing, such as lists, still answer; writes that encrypt answer `503 ENCRYPTION_UNAVAILABLE`.

## Erasure key missing

A decryption found a tenant's erasure key absent.

1. Check whether the tenant is departing: the Tender Service destroys the key at its destruction step (LLD §9.2). A late read after that is expected and the count stops.
2. If the tenant is not departing, the key was removed or the key name template differs. Check `transit.erasureKeyTemplate` against the key in OpenBao and escalate to the platform team. The contacts of the tenant cannot be read until the key is back.

## Catalog code

The Catalog no longer knows `TENDER_BD`, `PROCUREMENT` or `CONTRACTS`; the label names the code.

1. Read the Catalog's department list and compare it with the three codes.
2. Align the configuration: the Catalog owns the codes, so ask its owners whether a code was renamed. Cached ids keep serving for 24 hours past expiry; after that a route that needs the department answers `503 DEPARTMENTS_UNAVAILABLE`.

## Peer identity

A peer answered `401` or `403` to this service.

1. Read `dependency` and `code` on the alert. For the Tender Service document check, the service may be sending the wrong identity.
2. Check the peer's AuthorizationPolicy: it must admit the `company-records` service account in `tender-app`, and the chart's `mesh.peers` lists the workloads that call it.
3. Check the system-caller headers the client sends against the contract.

## Document check

More than half of the document checks against the Tender Service failed for 10 minutes. A write that names a document answers `503 DOCUMENT_CHECK_UNAVAILABLE`, and nothing is written.

1. Check the Tender Service's health and its latest deploy.
2. Check the NetworkPolicy and the mesh policy between the two services.

## Outbox stuck

The oldest unpublished event is older than 5 minutes.

1. Check SNS reachability from the pod and the topic named by `events.topicArn`.
2. Read the relay's log lines in the API pods. The relay retries with the library's backoff; an event that fails every attempt moves to `outbox_dead_letters`.
3. Check that the schema registry holds every produced event type. The server does not start for a type the registry lacks.

## Audit delivery

The oldest undelivered audit entry is older than 15 minutes.

1. Check Audit Log's health and the route from the pod to it.
2. An entry type Audit Log does not know yet waits and retries without limit until the type is registered. Check with the Audit Log owners that the taxonomy is deployed.
3. The delivery uses the `cr_audit_drainer` pool. Check its connections on `platform_db_pool_connections{pool=...}`.

## Contact rehash

A tenant has held contact hashes under an earlier key version for 48 hours. The CronJob runs daily at 04:00 UTC and pushes `contact_hash_stale_tenants`, the tenants still behind after the run.

1. Run the CronJob by hand: `kubectl create job --from=cronjob/company-records-contact-rehash rehash-manual`.
2. Read its log. The run goes on after a tenant whose key could not be read, ends as failed, and names each such tenant; check it with the [`key-store`](#key-store) steps.
3. A tenant counted as behind without a failure had a record that kept changing through three passes. The next run takes it again.

## Job stale

A CronJob has not succeeded within its stale-after time, has never succeeded, or Kubernetes reports a failed run.

1. List the CronJob's runs: `kubectl get jobs -n tender-app -l app.kubernetes.io/instance=company-records`.
2. Read the last run's log. A job exits non-zero on failure and pushes its last success only when it finishes every item.
3. Check the Pushgateway is reachable from the pod (`pushgateway.url`).
4. A suspended CronJob does not run. The restore runbook suspends the CronJobs, so resume them after a restore.

## Pod restarting

A pod restarted more than 3 times in 30 minutes.

1. Read the pod's previous log (`kubectl logs --previous`) and events.
2. A start that fails on its checks logs the reason and exits: a pool connected as the wrong role, a restore epoch below the published one, a missing OpenBao entry `company-records/restore-epoch` (seed it at 1 before the first deployment; if it was lost, set it to `service_state.restore_epoch`), or an event type the schema registry lacks.
3. An out-of-memory kill shows as `OOMKilled` in the pod status; raise `resources.limits` and open a ticket for the cause.

## Restore

Run after the database is restored to an earlier point (LLD §9.1).

1. Scale the `company-records` Deployment to zero and suspend its CronJobs.
2. Restore the database to the chosen point.
3. Read the OpenBao entry `company-records/restore-epoch`. Write an epoch above it first, then set `service_state.restore_epoch` to the new value under `cr_operator`.
4. Run the restore repair Job, with the restore point as an RFC 3339 time, the environment's values file and the image digest that is deployed:

   ```
   helm template company-records deploy/helm/company-records -n tender-app \
     -f deploy/helm/company-records/values.yaml -f deploy/helm/company-records/values-<env>.yaml \
     --set image.digest=<digest> \
     --set restoreRepair.enabled=true --set restoreRepair.restorePoint=<time> \
     --show-only templates/restore-repair-job.yaml | kubectl apply -n tender-app -f -
   ```

   That template holds the Job and its NetworkPolicy. Never apply the whole render during a restore: it starts the API and resumes the CronJobs. The Job runs `jobs restore-repair` once. It checks every tenant the Tender Service's destruction register lists as changed after the restore point and every tenant in the restored database. A tenant the register lists, or whose `tenant.records_deleted` entry Audit Log holds after the restore point, is deleted again; the deletion entry is written only when Audit Log holds none. For every other tenant that is not closed it re-applies each `privacy.contact_erasure` entry from one hour before the restore point by its stored hash, raising the record version and writing a change event and the record's own audit entry, and no second request entry. The run goes on past a tenant that fails and ends as failed naming each one; read the Job log, fix the cause (Audit Log or the Tender Service unreachable, the key service down), delete the finished Job (`kubectl delete job company-records-restore-repair -n tender-app`) and run the command again, which does the same work only once. `job_items_total` reports `checked`, `tenants_deleted`, `erasures_applied`, `skipped` and `failed`.
5. Resume the Deployment and the CronJobs. Every event and records-read page carries the new epoch, and the Tender Service resynchronises each tenant's copy on the next event.
6. List the other changes made after the restore point from the audit entries, by record and action, and have the Tenant Admins re-enter them.
