---
name: Bug report
about: Report a defect in company-records (an HTTP route, a CronJob, the database, the outbox, CI)
title: '[BUG] '
labels: bug
assignees: ''
---

## Description

The defect.

## Service version

`github.com/BCBP-SOLUTIONS-FZC-LLC/company-records`: tag or commit SHA.

## Environment

- [ ] Local (`make run` against `make docker-up`)
- [ ] Dev
- [ ] Staging
- [ ] Production

## Affected area

- [ ] User route under `/api/v1`
- [ ] Internal route under `/api/v1/internal`
- [ ] CronJob (`cmd/jobs <name>`)
- [ ] Migration (`cmd/migrate`) or row-level security
- [ ] Outbox relay or audit delivery
- [ ] CI or the Helm chart

## Area of the records

Clients, vendors, trades, content library or privacy.

## Steps to reproduce

1.
2.
3.

## Expected behaviour

What should happen, with the LLD section that says so.

## Actual behaviour

What happened: the status, the problem body's `errorCode`, log lines and the `trace_id`.

```
log output or problem body
```

## Additional context

PostgreSQL or PgBouncer settings, related issues.
