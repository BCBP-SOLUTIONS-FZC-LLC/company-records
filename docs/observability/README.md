# Observability

The Company Records Service follows the Enterprise Platform Observability Standard. Its design is LLD §7.4: metrics, objectives and alerts. The runbooks are in [runbooks.md](../runbooks.md).

## Files

| File | Holds |
| :--- | :--- |
| [metric-registry.md](metric-registry.md) | Every metric the service emits, with its type and labels |
| [runbooks.md](../runbooks.md) | One section per runbook anchor, with the alerts that point to it, and the restore runbook |
| `deploy/helm/company-records/files/company_records_alerts.yaml` | The alert and recording rules, shipped by the chart's PrometheusRule |
| `deploy/helm/company-records/files/company_records_alerts_test.yaml` | The promtool tests of those rules |

`make alerts-check` checks the rules and runs their tests.

## Platform libraries

Every log, metric and trace goes through `platform-gincommon`.

- The router mounts the library's observability chain on every route: panic recovery, request id, tracing, correlation headers, metrics, logging and the request timeout ([router.go](../../internal/adapter/inbound/http/router.go)).
- The library's configuration takes the service name and the domain from `SERVICE_NAME` (`company-records`) and `OBSERVABILITY_DOMAIN` (`tender_management`) ([boot.go](../../cmd/internal/boot/boot.go)).
- `platform-pgcommon` records the pool and query metrics and adds a span per statement.
- `platform-events` records the outbox metrics, and `platform-audit` the audit delivery metrics.

## Metric tiers

| Tier | Prefix | Built by |
| :--- | :--- | :--- |
| 1, platform | `platform_*` | The platform libraries, on the shared registry |
| 2, domain | `tender_management_*` | Shared with another service; none defined |
| 3, service | `tender_management_company_records_*` | This service, with gincommon constructors |

Service collectors are built only in `internal/adapter/outbound/metrics`. Each CronJob pushes its run metrics to the Pushgateway under the job name `company-records-jobs`, grouped by `cronjob`.

## Endpoints

| Workload | Port | Paths |
| :--- | :--- | :--- |
| API (`cmd/server`) | `HTTP_PORT`, 8080 in the chart | `/healthz`, `/readyz` |
| API (`cmd/server`) | `METRICS_PORT`, 9090 in the chart | `/metrics` |

## Objectives

Over 30 days: availability 99.9 percent of user and mesh requests answer without a `5xx`; 99 percent of user reads answer within 300 ms; 99 percent of writes answer within 1 s. The recording rules and the burn-rate alerts are in the rule file.

## Checks

| Check | Runs | Enforces |
| :--- | :--- | :--- |
| `.github/scripts/check-metric-naming.sh` | CI quality job | No `prometheus.New*` outside the metrics package; names, suffixes and label names |
| `make metrics-lint` | CI quality job | The library's metricslint in strict mode over a real scrape, the registry document check and the metric references under `deploy/` and `docs/` |
| `make alerts-check` | CI quality job and `make ci` | `promtool check rules` and `promtool test rules` |

## Logs and traces

- A log line carries the tenant, the route, the record id and the trace id, and never a contact, an address, a title, a summary or an answer text (LLD §7.4 item 1).
- A `5xx` logs at error level. A `4xx` logs at info level without a stack.
- Sampling is parent-based at `OTEL_TRACES_SAMPLER_ARG`. Job runs are always sampled.
