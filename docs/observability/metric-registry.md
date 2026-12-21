# Metric registry

This registry lists every metric the Company Records Service emits. The service metrics come from LLD §7.4. The platform metrics come from the Platform Observability Registry of `platform-gincommon`, at the version `go.mod` pins.

`make metrics-lint` fails when a scraped service metric, or one of its labels, is missing from the Tier 3 table below, and when a row's Built value disagrees with the collectors in the source (`.github/scripts/metrics-inventory.py --check`).

## Identity labels

The HTTP library injects three labels on every series. No call site sets them.

| Label | Value |
| :--- | :--- |
| `domain` | `tender_management` |
| `service` | `company-records` |
| `environment` | `local`, `dev`, `test`, `staging` or `prod` |

The tables list each metric's own labels only.

## Naming and label rules

- Service metrics start with `tender_management_company_records_`, written `..._` in the tables.
- A counter ends in `_total`. A duration is a `_seconds` histogram.
- No label ends in `_id`, and none is named `job`. A CronJob's series carry `cronjob`, which the Pushgateway grouping key adds.
- A label holding a peer's value keeps at most 50 distinct values per process. Further values are reported as `__other__`.

`.github/scripts/check-metric-naming.sh` checks these rules in the source. The HTTP library's constructors refuse a prohibited label or a name outside the service prefix at start.

## Tier 1: platform metrics

The platform libraries record these on the shared registry. The service does not construct them.

| Family | Library | Series |
| :--- | :--- | :--- |
| HTTP server | platform-gincommon | `platform_http_*`, `platform_build_info`, `platform_unclassified_errors_total` |
| Events and outbox | platform-events | `platform_messages_*`, `platform_outbox_*`, `platform_dependency_request_seconds`, `platform_library_info` |
| Database pools | platform-pgcommon | `platform_db_*` |
| Audit delivery | platform-audit | `platform_audit_*` |

Running `python3 .github/scripts/metrics-inventory.py <registry.json> <scrape> <version>` renders the full list with labels and meanings from a scrape. The alert rules use `platform_http_requests_total`, `platform_http_request_duration_seconds`, `platform_dependency_request_seconds`, `platform_outbox_oldest_pending_age_seconds` and `platform_audit_oldest_pending_age_seconds`.

## Tier 2: domain metrics

The service defines none.

## Tier 3: service metrics

| Metric | Type | Labels | Values | Meaning | Built |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `..._security_events_total` | counter | `event` | `tenancy_violation` for a refusal by row-level security; other names as the handlers record them | Security events by name | yes |
| `..._peer_unmapped_errors_total` | counter | `dependency`, `code` | Peer name and the status or code no mapping covers | Peer answers that no mapping covers | yes |
| `..._erasure_key_missing_total` | counter | - | - | Decryptions that found the tenant's key absent | yes |
| `..._catalog_code_missing_total` | counter | `code` | `TENDER_BD`, `PROCUREMENT`, `CONTRACTS` | Department codes the Catalog no longer knows | yes |
| `..._document_check_refusals_total` | counter | `reason` | The refusal reasons of the document check (LLD §4.8) | Document checks that refused a version; the vendor routes call it for a newly named prequalification document | yes |
| `..._idempotency_outcomes_total` | counter | `result` | `new`, `replay`, `takeover`, `reused`, `in_flight` | Idempotency key outcomes | yes |
| `..._contact_hash_stale_tenants` | gauge | - | - | Tenants still behind the latest key version after the re-hash run | yes |
| `..._job_last_success_timestamp_seconds` | gauge | - | - | Time of the last run that finished every item | yes |
| `..._job_interval_seconds` | gauge | - | - | The CronJob's schedule interval | yes |
| `..._job_stale_after_seconds` | gauge | - | - | The CronJob's staleness threshold | yes |
| `..._job_items_total` | counter | `result` | The per-item results of a run | Items a CronJob run handled, by result | yes |

The job series are pushed to the Pushgateway under the job name `company-records-jobs`, grouped by `cronjob`. The contact re-hash job pushes `..._contact_hash_stale_tenants` after a run that reached its end, and its `..._job_items_total` results are `rehashed` (records) and `current`, `closed` and `behind` (tenants).
