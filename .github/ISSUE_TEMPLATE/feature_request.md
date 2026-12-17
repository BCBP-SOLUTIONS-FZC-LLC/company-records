---
name: Feature request
about: Propose a route, an event, a job or a behaviour of company-records
title: '[FEAT] '
labels: enhancement
assignees: ''
---

## Problem

The problem, and who meets it: the frontend, a peer service, an operator.

## Proposed change

The route, event or behaviour, and the LLD section it belongs to (`docs/lld/company_records_service.md` §...). A change the LLD does not describe needs a design change first.

```yaml
# a path or a field of api/openapi.yaml, or a message of api/asyncapi.yaml
```

## Affected areas

- [ ] Records: clients, vendors, trades, content library or privacy
- [ ] Contract: `api/openapi.yaml` or `api/asyncapi.yaml`
- [ ] Database: a new migration
- [ ] CronJob
- [ ] Chart or alert rules

## Design constraints

- Does a new table hold tenant data, and so need row-level security on `app.tenant_id`?
- Does the change write an audit entry or an event, in the same transaction as the state change?
- Does a new route that creates something need `Idempotency-Key`?
- Does it call a peer, and so need its call outside the transaction?

## Alternatives considered

Other approaches, and why they were set aside.

## Acceptance criteria

- [ ]
- [ ]
- [ ]
