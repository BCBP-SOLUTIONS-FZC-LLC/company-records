# Company Records Service — Low-Level Design

| Field | Value |
| :--- | :--- |
| Version | 0.4 |
| Date | 24 December 2026 |
| Status | Draft for review |
| HLD | Tender HLD v0.25 (`tender_hld.md`), §5.6 |
| Contract | Tender–Company Records contract v0.8 (`contracts/tender_company_records_contract.md`) |
| Phase | 2 (Tender HLD §19.9) |
| Companion files | `company_records_openapi.yaml`, `company_records_asyncapi.yaml`, `company_records_alerts.yaml`, `company_records_alerts_test.yaml`, `db/company_records.dbml` |

This document is assembled from the stage documents in this folder (`stage1_domain_schema.md`, `stage2_api_events.md`, `stage3_operations.md`) and `open_items.md` by `build_lld.py`. A change goes into a stage document, and the LLD is rebuilt.

## Table of Contents

<!-- toc -->
- [1. Scope](#1-scope)
  - [1.1 Purpose](#11-purpose)
  - [1.2 In and out of scope](#12-in-and-out-of-scope)
  - [1.3 Peers](#13-peers)
- [2. Domain Model](#2-domain-model)
  - [2.1 Clients](#21-clients)
  - [2.2 Vendors](#22-vendors)
  - [2.3 Contacts and erasure](#23-contacts-and-erasure)
  - [2.4 Content library](#24-content-library)
  - [2.5 Restore epoch, record versions and concurrency](#25-restore-epoch-record-versions-and-concurrency)
  - [2.6 Audit trail](#26-audit-trail)
  - [2.7 Retention and tenant deletion](#27-retention-and-tenant-deletion)
  - [2.8 Trades](#28-trades)
- [3. Data Model](#3-data-model)
  - [3.1 `service_state`](#31-service_state)
  - [3.2 `client`](#32-client)
  - [3.3 `contact_lookup`](#33-contact_lookup)
  - [3.4 `vendor`](#34-vendor)
  - [3.5 `library_item`](#35-library_item)
  - [3.6 `library_item_version`](#36-library_item_version)
  - [3.7 Library-owned tables](#37-library-owned-tables)
  - [3.8 `idempotency_key`](#38-idempotency_key)
  - [3.9 `trade` and `vendor_trade`](#39-trade-and-vendor_trade)
  - [3.10 `tenant_closure`](#310-tenant_closure)
  - [3.11 Schema check](#311-schema-check)
- [4. API](#4-api)
  - [4.1 Callers and authorization](#41-callers-and-authorization)
  - [4.2 Errors](#42-errors)
  - [4.3 Idempotency](#43-idempotency)
  - [4.4 Lists](#44-lists)
  - [4.5 Writes and their effects](#45-writes-and-their-effects)
  - [4.6 Clients](#46-clients)
  - [4.7 Vendors](#47-vendors)
  - [4.8 Library](#48-library)
  - [4.9 Privacy](#49-privacy)
  - [4.10 Mesh routes](#410-mesh-routes)
  - [4.11 Error codes](#411-error-codes)
  - [4.12 Bodies](#412-bodies)
- [5. Events](#5-events)
  - [5.1 Events per write](#51-events-per-write)
- [6. Security](#6-security)
  - [6.1 Database and tenant isolation](#61-database-and-tenant-isolation)
  - [6.2 Encryption](#62-encryption)
  - [6.3 Mesh and network](#63-mesh-and-network)
- [7. Operations](#7-operations)
  - [7.1 Workloads](#71-workloads)
  - [7.2 Caching](#72-caching)
  - [7.3 Failure handling](#73-failure-handling)
  - [7.4 Observability](#74-observability)
- [8. Deployment](#8-deployment)
  - [8.1 Chart values and probes](#81-chart-values-and-probes)
- [9. Restore and Departure](#9-restore-and-departure)
  - [9.1 Restore runbook](#91-restore-runbook)
  - [9.2 Tenant departure](#92-tenant-departure)
- [10. Edge Cases](#10-edge-cases)
  - [10.1 Domain and schema](#101-domain-and-schema)
  - [10.2 API](#102-api)
  - [10.3 Operations](#103-operations)
- [Appendix A — Design Decisions](#appendix-a--design-decisions)
  - [A.1 Changes from Tender LLD 0.1](#a1-changes-from-tender-lld-01)
- [Appendix B — Open Items](#appendix-b--open-items)
- [Revision history](#revision-history)
<!-- /toc -->

## 1. Scope

### 1.1 Purpose

The Company Records Service holds a tenant's clients, vendors and company content library (Tender HLD §5.6). It serves the routes that maintain them, announces every change on `companyrecords.events`, writes its own audit trail through platform-audit, and answers the Tender Service's mesh-only calls fixed by the Tender–Company Records contract. The Tender Service keeps a copy of these records, without contacts, and runs its checks against that copy.

### 1.2 In and out of scope

| In scope | Out of scope |
| :--- | :--- |
| Clients, vendors, library items and their versions | Invitations, citations and outcome records (the Tender Service) |
| Contacts, their lookup hashes, their erasure and access requests | Document custody: the files behind a record are Tender Service tenant-level document versions |
| The tenant's list of vendor trades | The lists of sectors and regions (the Domain Profile Service) |
| The expiry work list | Reports and analytics (the Tender Reporting Service) |
| The four mesh routes and three events of the contract | The tenant's erasure key lifecycle (the Tender Service creates and destroys it) |

### 1.3 Peers

| Peer | Direction | What |
| :--- | :--- | :--- |
| Tender Service | Both | Contract routes and events; the document-version read this service calls |
| Gateway | Inbound | Every user route, with the identity headers |
| Catalog | Outbound | The department read for `TENDER_BD`, `PROCUREMENT` and `CONTRACTS` |
| OpenBao | Outbound | Encryption and keyed hashing under the tenant's erasure key, through the platform encryption library |
| Audit Log | Outbound | Audit entries through platform-audit |
| SNS | Outbound | `companyrecords.events` through the platform-events outbox |

## 2. Domain Model

### 2.1 Clients

1. A Tender/BD user or a Tender Admin maintains the client records of the tenant.
2. A client has a name, a kind (`owner` or `consultant`), an optional sector and region, a tender portal address, contacts and correspondence addresses, and the packaging rules its submissions follow (Tender HLD §6.9.9). A Tender that names no sector or region of its own takes the client's.
3. The packaging rules hold the file naming rules, the folder hierarchy, the file-size limits, the required formats and the required client forms. They take the shape of the `PackagingRules` schema the Tender Service publishes, and the service validates them against it.
4. Two clients of one tenant cannot have names that match ignoring case. The rule covers archived clients, so an archived client keeps its name.
5. A client is retired by archiving it and returns by restoring it. A client row is deleted only by the tenant deletion of §2.7.
6. A client's contacts are named people. Each contact has a name, an email address, an optional telephone number and an optional role, of at most 200, 320, 50 and 100 characters. A correspondence address is 1 to 500 characters. The contacts and the correspondence addresses are one encrypted object on the client.
7. A client holds at most 50 contacts and 10 correspondence addresses. Two of its contacts cannot share an email address ignoring case.
8. Every change raises `record_version` by one, and is one `CompanyClientChanged` event and one audit entry in the same transaction.

| From | To | Cause | Who |
| :--- | :--- | :--- | :--- |
| (none) | active | The client is created. | Tender/BD user |
| active | archived | The client is archived. | Tender/BD user |
| archived | active | The client is restored. | Tender/BD user |

9. An archived client can be read, edited and restored. A new standing-qualification item cannot name it.

### 2.2 Vendors

1. A Procurement user maintains the vendor register.
2. A vendor has a name, an optional ERP reference, trades, contacts and notes.
3. Two vendors of one tenant cannot have names that match ignoring case. The rule covers archived vendors.
4. A vendor names at most 50 trades of the tenant's trade list (§2.8). A trade newly named must exist and not be retired. A trade kept from the vendor's previous state can be retired.
5. A vendor has an approval status per client: `approved`, `not_approved` or `pending_prequalification`. The service checks that each client id names a client of the tenant.
6. A vendor has its own prequalification: a validity end and at most 20 of the Tender Service's tenant-level document versions that support it. A version newly named passes the document check of the Tender–Company Records contract (§5.1) with purpose `vendor_prequalification`. A version kept from the vendor's previous state is not checked again.
7. A vendor is retired by archiving it and returns by restoring it. A vendor row is deleted only by the tenant deletion of §2.7.
8. A vendor's contacts and notes are one encrypted object, with at most 50 contacts and notes of at most 4,000 characters. Two of its contacts cannot share an email address ignoring case.
9. Every change raises `record_version` by one, and is one `CompanyVendorChanged` event and one audit entry in the same transaction.

| From | To | Cause | Who |
| :--- | :--- | :--- | :--- |
| (none) | active | The vendor is created. | Procurement user |
| active | archived | The vendor is archived. | Procurement user |
| archived | active | The vendor is restored. | Procurement user |

### 2.3 Contacts and erasure

1. Each contact email of a client or a vendor has a keyed hash in `contact_lookup`: the encryption library's keyed hash of the trimmed, lower-cased address under the tenant's erasure key, with the key version it was made under. The hashes are rewritten in the transaction that changes the contacts.
2. A rotation of the tenant's key is followed by a daily job that re-hashes every contact of the tenant under the new key version (§7.1). Until it finishes, a lookup hashes under every key version present and under the key's latest. It reads the versions again after the search and searches again when a new one appeared, at most three times, and answers `503 SERVICE_UNAVAILABLE` when they still change.
3. A client match hashes the sender's address under each key version present and reads the client rows of the tenant's active clients with that hash. Exactly one, none or several clients match, and the contract's match route reports at most two.
4. A person's erasure or access request is served by hashing the person's address under each key version present and reading every client and vendor row with one of those hashes. For each record, the service rewrites the encrypted object without the contact and deletes the contact's hash. The record stays. A privacy request is processed in the request: the request's audit entry is one transaction and each record an erasure changes is one transaction. An access request changes nothing. A record that changes between its read and its lock is read again, up to three times in all, and a record that still moves answers `409 OPTIMISTIC_LOCK_CONFLICT`; the records already changed stay changed, and a repeat of the request finishes the rest.
5. An erasure raises the record's `record_version`, and is one change event and one `client.contact_erased` or `vendor.contact_erased` audit entry. The event carries no contact.

### 2.4 Content library

1. The library holds company material that serves many Tenders: `cv`, `certificate`, `financial_statement`, `project_sheet`, `policy`, `standing_qualification` and `approved_answer`.
2. An approver of the item's owning department, or the Tenant Admin, creates and maintains an item. The owning department is checked against the tenant's departments when the item is created (§4.8 item 6).
3. An item has a kind and an owning department, fixed for its life. A `standing_qualification` names the client it holds with, fixed for its life, and the client must be active when the item is created. An `approved_answer` promoted from a Section names the content version and the Tender it came from.
4. Every change to an item is a new version. A version has a title, an optional summary of at most 2,000 characters, an approved answer's text of at most 50,000 characters, a validity end or a review-by date, at most 20 tenant-level document versions behind it, and the `retired` flag. A version is never updated.
5. An id repeated in `document_version_ids` is kept once, in the order of its first appearance, and the limit of 20 counts the entries of the body. A body without `document_version_ids` names no documents. A document version newly named on a library version passes the document check of the Tender–Company Records contract (§5.1) with purpose `library_item`. A version carried forward from the item's previous version is not checked again.
6. A version number is one above the item's highest version. The first is 1, and the first version is not retired.
7. A version carries exactly one of a validity end and a review-by date. A fixed validity end is used where the material has one; otherwise the owning department sets a review-by date.
8. An item counts as expired after its validity end, or after its review-by date when it has none, in UTC. Expiry is computed on read.
9. An item is retired when its current version has `retired` true. A retirement and a return are new versions. A retired item accepts only a version with `retired` false.
10. A renewal or a rename is a new version. The body of a new version is the whole content of that version: a summary, an answer text or a list of documents the body leaves out is empty in the new version. Only a retirement and a return copy the previous version's content forward.
11. A promotion creates an `approved_answer` item from the Tender Service's call (contract §4.1). One item exists per source content version: a repeated call, or a call racing another for the same content version, finds the item and answers its first version, and the first title stands.
12. The expiry work list of a department lists the items it owns that are not retired and whose current validity end or review-by date is already past or within the warning window of its kind, soonest first. The window is 90 days for a `certificate` or a `financial_statement` and 60 days for every other kind.
13. Every new version is one `CompanyLibraryItemVersioned` event and one audit entry in the same transaction.

| From | To | Cause | Who |
| :--- | :--- | :--- | :--- |
| (none) | active | The first version is recorded. | Owning department approver; Tenant Admin; the Tender Service's promotion |
| active | retired | A version with `retired` true is recorded. | Owning department approver; Tenant Admin |
| retired | active | A version with `retired` false is recorded. | Owning department approver; Tenant Admin |

### 2.5 Restore epoch, record versions and concurrency

1. `service_state` holds one row with `restore_epoch`, starting at 1.
2. After a point-in-time restore, and before the service takes traffic again, the restore runbook sets `restore_epoch` to one above the highest epoch ever published. The runbook records each epoch it sets outside the database.
3. A restore epoch entry that is present but holds no valid epoch is refused at start, as an absent entry is, and is never read as epoch 0 (§8.1 item 2). Every event carries the `restore_epoch` read in the transaction that writes it. Every records-read item carries the `restore_epoch` current when its page is read.
4. The `record_version` of a client, a vendor or a trade starts at 1 and rises by one with each change, archive, retirement, restore and erasure included. After a restore it continues from the restored row.
5. Every route that changes a client, a vendor or a trade, archive, retirement and restore included, takes the expected `record_version` and is refused with a conflict when it differs. An erasure takes no expected version, so an edit racing it answers a conflict.
6. A new library version names the version number it follows. A second version racing it for the same number fails the unique key and answers a conflict.
7. A write that newly names a trade, and the creation of a standing qualification, hold a shared lock on the trade or client row in the effect transaction. A retirement or an archive at the same moment either waits for it or goes first, and then the write is refused.

### 2.6 Audit trail

1. Every change writes one audit entry through platform-audit, in the change's transaction, into the library's `pending_audit_entries` table. The service checks the entry first, so one the library would refuse, for its size for example, fails the change instead of being dropped.
2. An entry carries the tenant, the actor, the record kind and id, the record version or version number, the action and the names of the changed fields. A clear field also carries the SHA-256 of its new value. An encrypted field (contacts, addresses, notes, summary, answer text) and a library title carry their name only, because a title can carry a name from promoted content.
3. The entry type is `company_records.` followed by the action, such as `company_records.client.created`. The actions are `trade.created`, `trade.renamed`, `trade.retired`, `trade.returned`, `client.created`, `client.updated`, `client.archived`, `client.restored`, `client.contact_erased`, `vendor.created`, `vendor.updated`, `vendor.archived`, `vendor.restored`, `vendor.contact_erased`, `library.versioned` (the first version of an item a person creates included), `library.retired`, `library.returned`, `library.promoted`, `privacy.contact_erasure`, `privacy.contact_access` (for each privacy request, in parts of at most 50 records, with its basis, reference and the records touched, and no address; every part of an erasure also carries the keyed contact hashes with their key versions, so a restore can re-apply it, Appendix A, S3-9) and `tenant.records_deleted`, written with the tenant's closure row and kept out of the delete, so Audit Log receives it.
4. Audit Log registers the 21 entry types for the producer `company-records` only (Audit Log rev 0.54, D-35). `client.contact_erased`, `vendor.contact_erased`, `privacy.contact_erasure` and `tenant.records_deleted` are kept under `compliance_7y`, so a subject's own erasure sweep never removes the record of an erasure; the others under `security_3y`. While a type is not yet registered, platform-audit keeps the entries pending and retries them.
5. The actor is the person whose request makes the change. A promotion names the approver of the contract's body. A tenant deletion names the service-account actor `00000000-0000-0000-0000-0000000000c1`, which Audit Log reserves for automated actions of services outside IAM (`IAM/audit-log-lld.md`, D-25), and is sent with the role `iam-system`. A contact erasure that the restore repair applies again writes the record's entry with that same actor and no person, because no person makes the repair; the entry of the original erasure keeps its person.
6. An entry's idempotency key is derived from the action, the record id, the restore epoch and the record version or version number. The epoch keeps a version that repeats after a restore from reusing a key. A privacy request's key is derived from the action, the id the service gives the request, the restore epoch and the part number, and the tenant deletion's from the action and the tenant id. The entry's time is the time of the change's transaction.

### 2.7 Retention and tenant deletion

1. Clients, vendors, library items and their versions are kept for the life of the tenant. A Tender's purge does nothing to them.
2. The Tender Service's departure job calls the deletion route (contract §4.4). Its first transaction records the tenant's `tenant_closure` row (§3.10) and the `tenant.records_deleted` audit entry. From then on an insert or an update of the tenant's rows is refused and answers `409 TENANT_CLOSED`. The closure row is never deleted.
3. The route then deletes, under the tenant deletion role, in batches of 1,000 rows per table, each in its own transaction, within an 8 s route budget (§9.2), the tenant's library versions, then its library items, then its contact hashes, vendor trades, clients, vendors and trades, its `idempotency_key` rows, and the tenant's unpublished `outbox_events` and `outbox_dead_letters` rows, so no further event is published for the tenant. The events library's per-tenant purge deletes the `outbox_events` rows in one statement and one transaction. The library's discard of dead letters does not join the route's transaction, so the route deletes the `outbox_dead_letters` rows directly in batches; this is the one write to the library's outbox tables outside the library (Appendix A, S3-12).
4. The idempotency keys of every keyed route are stored and expire as §4.3 states.

### 2.8 Trades

1. The trade list is the tenant's own vocabulary of vendor trades. A Procurement approver or the Tenant Admin maintains it, and every member reads it.
2. A trade has a name of 1 to 100 characters, trimmed. Two trades of one tenant cannot have names that match ignoring case, retired trades included.
3. A trade leaves use by being retired and returns by the reverse. A retired trade can be renamed. A trade is deleted only by the tenant deletion of §2.7.
4. A rename shows on every vendor that names the trade. It changes no vendor's `record_version` and publishes no event, because the vendor event carries no trade.
5. Every change raises the trade's `record_version` by one and writes one audit entry in the same transaction.

## 3. Data Model

Every table except `service_state` carries `tenant_id` and row-level security on it. Identifiers are UUID version 7. A foreign key names `(tenant_id, id)`, so a row never references another tenant's row; each referenced table carries `UNIQUE (tenant_id, id)`. Every table has `created_at` and `updated_at`, except `contact_lookup` and `vendor_trade`, which have neither, `tenant_closure`, which has only `closed_at`, `library_item_version` and `idempotency_key`, which have only `created_at`, and `service_state`, which has only `updated_at`. The platform libraries create and version `outbox_events`, `outbox_dead_letters` (platform-events) and `pending_audit_entries` (platform-audit) through their own migrations.

```mermaid
erDiagram
  client ||--o{ contact_lookup : "contact hashes"
  vendor ||--o{ contact_lookup : "contact hashes"
  vendor ||--o{ vendor_trade : "trades"
  trade ||--o{ vendor_trade : "vendors"
  client ||--o{ library_item : "standing qualification"
  library_item ||--|{ library_item_version : "versions"
```

### 3.1 `service_state`

One row for the whole database. No row-level security.

| Column | Type | Notes |
| :--- | :--- | :--- |
| `id` | `smallint` | Primary key. CHECK `id = 1`. |
| `restore_epoch` | `int NOT NULL DEFAULT 1` | CHECK > 0. Set only by the restore runbook. |
| `updated_at` | `timestamptz NOT NULL DEFAULT now()` | |

### 3.2 `client`

| Column | Type | Notes |
| :--- | :--- | :--- |
| `id` | `uuid` | Primary key. |
| `tenant_id` | `uuid NOT NULL` | |
| `name` | `text NOT NULL` | 1 to 200 characters, trimmed. A name of spaces only is refused. |
| `kind` | `text NOT NULL` | CHECK `kind IN ('owner', 'consultant')`. |
| `sector`, `region` | `text` | 1 to 64 characters each. NULL when none. |
| `portal_url` | `text` | An `https` URL of at most 2,048 characters. |
| `packaging_rules` | `jsonb` | The Client Packaging rule set, in the shape of the Tender Service's `PackagingRules`. NULL when none. |
| `archived_at` | `timestamptz` | Set on archive, cleared on restore. |
| `protected` | `text` | The sealed value under the tenant's erasure key, bound to the tenant, table and row: contacts and correspondence addresses. NULL until one is entered. |
| `record_version` | `bigint NOT NULL DEFAULT 1` | Raised by one with every change. |
| `created_at`, `updated_at` | `timestamptz NOT NULL DEFAULT now()` | |

Constraints: `UNIQUE (tenant_id, id)`; unique index `client_name_uq` on `(tenant_id, lower(name))`.
Indexes: `client_name_prefix_idx` on `(tenant_id, lower(name) text_pattern_ops, id)`, the client list and its name prefix.

### 3.3 `contact_lookup`

| Column | Type | Notes |
| :--- | :--- | :--- |
| `tenant_id` | `uuid NOT NULL` | |
| `email_hmac` | `text NOT NULL` | The encryption library's keyed hash of the trimmed, lower-cased email under the tenant's erasure key, prefixed with the key version. |
| `record_kind` | `text NOT NULL` | CHECK `record_kind IN ('client', 'vendor')`. |
| `client_id` | `uuid` | Foreign key to `client`, ON DELETE CASCADE. Set for a client contact. |
| `vendor_id` | `uuid` | Foreign key to `vendor`, ON DELETE CASCADE. Set for a vendor contact. |

Constraints: `CHECK ((record_kind = 'client') = (client_id IS NOT NULL) AND (record_kind = 'vendor') = (vendor_id IS NOT NULL))`; unique index `contact_lookup_uq` on `(tenant_id, email_hmac, record_kind, COALESCE(client_id, vendor_id))`.
Indexes: the unique index serves both the client match and the erasure lookup.

### 3.4 `vendor`

| Column | Type | Notes |
| :--- | :--- | :--- |
| `id` | `uuid` | Primary key. |
| `tenant_id` | `uuid NOT NULL` | |
| `name` | `text NOT NULL` | 1 to 200 characters, trimmed. A name of spaces only is refused. |
| `erp_reference` | `text` | The vendor's id in the tenant's ERP; at most 100 characters. |
| `client_approvals` | `jsonb NOT NULL DEFAULT '{}'` | Client id to `approved`, `not_approved` or `pending_prequalification`. |
| `prequalified_until` | `date` | End of the vendor's own prequalification. |
| `prequalification_document_ids` | `uuid[] NOT NULL DEFAULT '{}'` | At most 20 Tender Service tenant-level document versions. |
| `archived_at` | `timestamptz` | Set on archive, cleared on restore. |
| `protected` | `text` | The sealed value under the tenant's erasure key, bound to the tenant, table and row: contacts and notes. |
| `record_version` | `bigint NOT NULL DEFAULT 1` | Raised by one with every change. |
| `created_at`, `updated_at` | `timestamptz NOT NULL DEFAULT now()` | |

Constraints: `UNIQUE (tenant_id, id)`; unique index `vendor_name_uq` on `(tenant_id, lower(name))`; `CHECK (cardinality(prequalification_document_ids) <= 20)`.
Indexes: `vendor_name_prefix_idx` on `(tenant_id, lower(name) text_pattern_ops, id)`; `vendor_archived_at_idx` on `(tenant_id, archived_at)`, the active register. The trade filter reads `vendor_trade` (§3.9).

### 3.5 `library_item`

| Column | Type | Notes |
| :--- | :--- | :--- |
| `id` | `uuid` | Primary key. The item id of the contract. |
| `tenant_id` | `uuid NOT NULL` | |
| `kind` | `library_kind NOT NULL` | Enum of the seven kinds. Fixed for the item's life. |
| `owning_department_id` | `uuid NOT NULL` | IAM department id. No foreign key. Fixed for the item's life. |
| `client_id` | `uuid` | Foreign key to `client`, RESTRICT. Set only for a standing qualification. Fixed for the item's life. |
| `source_content_version_id` | `uuid` | The Section content version a promotion came from. No foreign key. |
| `source_tender_id` | `uuid` | The Tender of that content version. No foreign key. |
| `current_version_no` | `int NOT NULL DEFAULT 0` | The highest version number; 0 until the first version is inserted, in the same transaction as the item. |
| `retired` | `boolean NOT NULL DEFAULT false` | The current version's `retired`. |
| `current_expires_on` | `date` | The current version's validity end, or its review-by date. Serves the expiry work list. |
| `created_at`, `updated_at` | `timestamptz NOT NULL DEFAULT now()` | |

Constraints: `UNIQUE (tenant_id, id)`; `UNIQUE (tenant_id, source_content_version_id)`; `CHECK (client_id IS NULL OR kind = 'standing_qualification')`; `CHECK ((source_content_version_id IS NULL) = (source_tender_id IS NULL))`; `CHECK (source_content_version_id IS NULL OR kind = 'approved_answer')`.
Indexes: `library_item_department_kind_idx` on `(tenant_id, owning_department_id, kind)`; `library_item_expiry_idx` on `(tenant_id, owning_department_id, current_expires_on)` where `NOT retired`, the expiry work list.
Trigger: an update that changes `kind`, `owning_department_id`, `client_id`, `source_content_version_id` or `source_tender_id` is refused.

### 3.6 `library_item_version`

| Column | Type | Notes |
| :--- | :--- | :--- |
| `id` | `uuid` | Primary key. The version id citations hold. |
| `tenant_id` | `uuid NOT NULL` | |
| `item_id` | `uuid NOT NULL` | Foreign key to `library_item`, RESTRICT. |
| `version_no` | `int NOT NULL` | CHECK > 0. |
| `title` | `text NOT NULL` | 1 to 300 characters. |
| `valid_until` | `date` | |
| `review_by` | `date` | |
| `document_version_ids` | `uuid[] NOT NULL DEFAULT '{}'` | At most 20 Tender Service tenant-level document versions. |
| `retired` | `boolean NOT NULL DEFAULT false` | |
| `recorded_by_subject_id` | `uuid NOT NULL` | The person who recorded it; for a promotion, the approver. |
| `protected` | `text` | The sealed value under the tenant's erasure key, bound to the tenant, table and row: the summary and an approved answer's text. |
| `created_at` | `timestamptz NOT NULL DEFAULT now()` | |

Constraints: `UNIQUE (item_id, version_no)`; `CHECK (num_nonnulls(valid_until, review_by) = 1)`; `CHECK (cardinality(document_version_ids) <= 20)`.
Indexes: the unique key serves the current version and the version list.
Trigger on insert: `version_no` equals the item's `current_version_no` plus one; the first version is not retired; a retired item accepts only `retired` false; the same statement sets the item's `current_version_no`, `retired` and `current_expires_on`.
Trigger on update and delete: an update is refused. A delete is refused unless the current role is the tenant deletion role of §2.7.

### 3.7 Library-owned tables

| Table | Owner | Use |
| :--- | :--- | :--- |
| `outbox_events`, `outbox_dead_letters` | platform-events | Every event of the domain rules is enqueued in the change's transaction and published by the library's relay. |
| `pending_audit_entries` | platform-audit | Every audit entry of §2.6 is written in the change's transaction and delivered by the library. |

The service consumes no event, so it holds no `processed_events`.

### 3.8 `idempotency_key`

| Column | Type | Notes |
| :--- | :--- | :--- |
| `tenant_id` | `uuid NOT NULL` | |
| `idempotency_key` | `text NOT NULL` | 8 to 128 characters. |
| `fingerprint` | `text NOT NULL` | SHA-256 of the method, path and body. |
| `response_status` | `smallint` | NULL while a leased first request runs. |
| `result_id` | `uuid` | The record the request produced or changed. A replay reads it again. No body is stored. |
| `lease_until` | `timestamptz` | The lease of a request that calls a peer. NULL for a row written in the effect transaction. |
| `expires_at` | `timestamptz NOT NULL` | Creation time plus 24 hours. |
| `created_at` | `timestamptz NOT NULL DEFAULT now()` | |

Constraints: `PRIMARY KEY (tenant_id, idempotency_key)`. Indexes: `idempotency_key_expires_at_idx` on `(expires_at)`, the pruning job (§7.1).

### 3.9 `trade` and `vendor_trade`

`trade` is the tenant's list of trades (§2.8).

| Column | Type | Notes |
| :--- | :--- | :--- |
| `id` | `uuid` | Primary key. |
| `tenant_id` | `uuid NOT NULL` | |
| `name` | `text NOT NULL` | 1 to 100 characters. |
| `retired_at` | `timestamptz` | Set when the trade is retired, cleared when it returns. |
| `record_version` | `bigint NOT NULL DEFAULT 1` | Raised by one with every change. |
| `created_at`, `updated_at` | `timestamptz NOT NULL DEFAULT now()` | |

Constraints: `UNIQUE (tenant_id, id)`; unique index `trade_name_uq` on `(tenant_id, lower(name))`.

`vendor_trade` holds the trades of each vendor.

| Column | Type | Notes |
| :--- | :--- | :--- |
| `tenant_id` | `uuid NOT NULL` | |
| `vendor_id` | `uuid NOT NULL` | Foreign key to `vendor`, ON DELETE CASCADE. |
| `trade_id` | `uuid NOT NULL` | Foreign key to `trade`, RESTRICT. |

Constraints: `PRIMARY KEY (tenant_id, vendor_id, trade_id)`. Indexes: `vendor_trade_trade_idx` on `(tenant_id, trade_id, vendor_id)`, the trade filter.

### 3.10 `tenant_closure`

| Column | Type | Notes |
| :--- | :--- | :--- |
| `tenant_id` | `uuid` | Primary key. The departed tenant. |
| `closed_at` | `timestamptz NOT NULL DEFAULT now()` | When the deletion route first ran. |

A trigger on insert and update of `trade`, `client`, `vendor`, `vendor_trade`, `contact_lookup`, `library_item`, `library_item_version` and `idempotency_key` takes a shared transaction-level advisory lock on a key derived from the tenant id, then reads `tenant_closure`, and refuses the statement with an SQLSTATE of its own, `CR001`, when the tenant has a closure row. The service answers that code with `409 TENANT_CLOSED`. The deletion route takes the same lock exclusively before it inserts the row, so a write already running ends before the deletion starts. It waits at most 2 seconds for the lock, then answers `503 SERVICE_UNAVAILABLE`, and the Tender Service's repeat tries again.

### 3.11 Schema check

The DDL of the tables above, with their triggers, loads into PostgreSQL 18. Probes confirm:
- a second client whose name matches ignoring case is refused;
- version 2 before version 1, a retired first version and the retirement of a retired item are refused;
- the item's current version, retired flag and expiry follow each insert;
- a version with both or neither of the two dates is refused;
- a version update, and a version delete outside the deletion role, are refused;
- a change to an item's fixed columns is refused;
- a client on an item that is not a standing qualification, and a second item for one source content version, are refused;
- a contact hash row that names both a client and a vendor is refused;
- a second trade whose name matches ignoring case, and the deletion of a trade a vendor names, are refused;
- an insert or an update for a closed tenant is refused, and a closure waits for a write already running;
- the tenant deletion in the order of §2.7 completes under the deletion role.

## 4. API

### 4.1 Callers and authorization

1. A user route is reached through the gateway, which sets `x-user-id`, `x-tenant-id`, `x-tenant-roles` and `x-departments` (each department with the caller's level in it), as for the Tender Service (Tender HLD §3.3). A missing header answers `401 IDENTITY_MISSING`.
2. A member is any caller the gateway admits for the tenant. A Tender/BD user is a member of the department the Catalog code `TENDER_BD` resolves to, a Procurement user a member of the `PROCUREMENT` department and a Contracts user a member of the `CONTRACTS` department, at any level. A Procurement approver holds level `approver` in the `PROCUREMENT` department. The ids are resolved through the Catalog's department read and cached for 600 seconds, with 24 hours of stale-if-error. A Tender Admin holds `tender_admin`. A Tenant Admin holds `tenant_admin` or `tenant_owner`. A department approver is a caller whose `x-departments` gives level `approver` in the department concerned. A department that is not resolved, the zero id, has no members and no approvers, so an entry under it grants nothing.
3. Fresh authentication follows the Tender Service's rule (Tender LLD §12.8): the gateway marks the route and injects `x-auth-time`; the route refuses a missing value, one older than `FRESH_AUTH_MAX_AGE_SECONDS` (default 900) or one more than 60 s in the future with `401 FRESH_AUTHENTICATION_REQUIRED`. The OpenAPI file marks the two privacy routes `x-fresh-auth: true`.
4. A mesh route admits only the mesh identities the contract names, with the system-caller headers (contract §6). Another mesh identity answers `403 CALLER_NOT_ADMITTED`, and a path tenant that differs from `x-tenant-id` answers `403 TENANT_PATH_MISMATCH`.
5. A refusal of a role or department level answers `403 ROLE_INSUFFICIENT`.

### 4.2 Errors

Every error is the platform's RFC 9457 problem document with `errorCode` (contract §6). The codes of this service are listed in §4.11. A malformed body, one over a limit of the schemas or one over 1 MiB, on a user route answers `400 VALIDATION_FAILED`; on a mesh route it answers `422 VALIDATION_FAILED`, as the contract states. A text that is not valid UTF-8 or holds a control character other than a tab, a line feed or a carriage return counts as malformed. A body that is not `application/json` answers `415 UNSUPPORTED_MEDIA_TYPE`.

### 4.3 Idempotency

1. A route that creates something takes a required `Idempotency-Key` header of 8 to 128 characters. A missing or malformed key answers `400 VALIDATION_FAILED` naming the header.
2. A route that runs the document check (a peer call) inserts the key row first, with the request's SHA-256 fingerprint and a 30-second lease, in its own transaction, and completes it in the effect transaction. The four library write routes take the same path, the retire and restore routes included: a repeat of either with a stale `expected_version_no` answers what the first request did. Every other route inserts the completed row in the effect transaction. A row expires after 24 hours. A row past its expiry counts as absent, whether or not the prune has removed it, and a new request takes it over.
3. The completed row keeps the response status and the id of the record it produced, never a body.
4. A repeat with the same fingerprint answers the stored status with the record as it stands now, shaped for the caller as a read is, with the header `Idempotent-Replayed: true`. A repeat while a lease is live answers `409 IDEMPOTENCY_KEY_IN_FLIGHT`. On a route that writes the key in the effect transaction, a concurrent repeat waits on the key's primary key and then replays. A repeat after a lease passed with no completion runs the request again. A leased request that fails deletes its key row, so a repeat runs at once. A repeat with another fingerprint answers `422 IDEMPOTENCY_KEY_REUSED`.
5. A route that changes an existing record takes the expected `record_version` (clients, vendors, trades) or `expected_version_no` (library). A library route takes it together with its `Idempotency-Key`. A mismatch answers `409 OPTIMISTIC_LOCK_CONFLICT` with the current value.

### 4.4 Lists

Every list is keyset-paged: an opaque `cursor` from the previous page's `next_cursor`, and `limit` 1 to 100, default 50. An invalid cursor answers `400 INVALID_CURSOR`. A cursor is at most 1,668 characters, the most a name of 200 characters gives, so every `next_cursor` is accepted. A name-ordered list pages on `(lower(name), id)`, the library list on `id`, the version list on `version_no` descending, and the expiry work list on `(expires_on, item_id)`.

### 4.5 Writes and their effects

Every write runs in one transaction that changes the record, enqueues its event through platform-events and writes its audit entry through platform-audit (§2.6). A trade has no event. A write refused because the tenant is closed answers `409 TENANT_CLOSED` (§2.7). A write that names a document version first runs the document check of contract §5.1, before the transaction. A version whose malware scan still runs answers `409 DOCUMENT_SCAN_PENDING`, and a version the scan blocked answers `422 DOCUMENT_REFERENCE_INVALID`. When a request names both, the `422` is answered. An answer whose scan state is missing or unknown counts as no answer: the route answers `503 DOCUMENT_CHECK_UNAVAILABLE`, because a file is never taken as clean without a verdict. The Tender Service answering `503` or timing out after 1 s and one retry answers `503 DOCUMENT_CHECK_UNAVAILABLE`, and nothing is written. A `401` or `403` from the Tender Service is a configuration fault: the route answers `503 DOCUMENT_CHECK_UNAVAILABLE`, logs the status and counts it on an alerting metric (§7.4).

### 4.6 Clients

| Route | Who | Request | Response | Errors |
| :--- | :--- | :--- | :--- | :--- |
| `GET /api/v1/clients` | Any member | Query `name_prefix`, `kind`, `include_archived` (default false), `cursor`, `limit` | `200 ClientPage`, ordered by name ignoring case | `INVALID_CURSOR` |
| `POST /api/v1/clients` (key) | Tender/BD user, Tender Admin | `ClientCreate`: `name`*, `kind`*, `sector`, `region`, `portal_url`, `packaging_rules`, `contacts`, `correspondence_addresses` | `201 Client` | `CLIENT_NAME_TAKEN` 409, `PACKAGING_RULES_INVALID` 422 |
| `GET /api/v1/clients/{client_id}` | Any member | Path | `200 Client` | `CLIENT_NOT_FOUND` 404 |
| `PATCH /api/v1/clients/{client_id}` | Tender/BD user, Tender Admin | `ClientUpdate`: `record_version`* and any field of `ClientCreate`. `contacts` and `correspondence_addresses` replace the whole list | `200 Client` | `CLIENT_NOT_FOUND`, `CLIENT_NAME_TAKEN`, `PACKAGING_RULES_INVALID`, `OPTIMISTIC_LOCK_CONFLICT` |
| `POST /api/v1/clients/{client_id}/archive` | Tender/BD user, Tender Admin | `RecordVersionRequest`: `record_version`* | `200 Client` | `CLIENT_NOT_FOUND`, `RECORD_ALREADY_ARCHIVED` 409, `OPTIMISTIC_LOCK_CONFLICT` |
| `POST /api/v1/clients/{client_id}/restore` | Tender/BD user, Tender Admin | `RecordVersionRequest` | `200 Client` | `CLIENT_NOT_FOUND`, `RECORD_NOT_ARCHIVED` 409, `OPTIMISTIC_LOCK_CONFLICT` |

1. `contacts` and `correspondence_addresses` are returned to a Tender/BD user, a Contracts user, a Tender Admin and a Tenant Admin, and left out for every other caller. The list leaves them out for every caller.
2. A change to `contacts` rewrites the contact hashes in the same transaction (§2.3).
3. Two contacts of one client cannot share an email address ignoring case; the body answers `400 VALIDATION_FAILED`.

### 4.7 Vendors

| Route | Who | Request | Response | Errors |
| :--- | :--- | :--- | :--- | :--- |
| `GET /api/v1/vendors` | Any member | Query `name_prefix`, `trade_id`, `client_id` with `approval` (the vendor's status for that client), `include_archived`, `cursor`, `limit` | `200 VendorPage`, ordered by name ignoring case | `INVALID_CURSOR` |
| `POST /api/v1/vendors` (key) | Procurement user | `VendorCreate`: `name`*, `erp_reference`, `trade_ids`, `client_approvals`, `prequalified_until`, `prequalification_document_ids`, `contacts`, `notes` | `201 Vendor` | `VENDOR_NAME_TAKEN` 409, `TRADE_REFERENCE_INVALID` 422, `CLIENT_REFERENCE_INVALID` 422, `DOCUMENT_REFERENCE_INVALID` 422, `DOCUMENT_SCAN_PENDING` 409, `DOCUMENT_CHECK_UNAVAILABLE` 503 |
| `GET /api/v1/vendors/{vendor_id}` | Any member | Path | `200 Vendor` | `VENDOR_NOT_FOUND` 404 |
| `PATCH /api/v1/vendors/{vendor_id}` | Procurement user | `VendorUpdate`: `record_version`* and any field of `VendorCreate`; lists replace whole | `200 Vendor` | `VENDOR_NOT_FOUND`, `VENDOR_NAME_TAKEN`, `TRADE_REFERENCE_INVALID`, `CLIENT_REFERENCE_INVALID`, `DOCUMENT_REFERENCE_INVALID`, `DOCUMENT_SCAN_PENDING`, `DOCUMENT_CHECK_UNAVAILABLE`, `OPTIMISTIC_LOCK_CONFLICT` |
| `POST /api/v1/vendors/{vendor_id}/archive` | Procurement user | `RecordVersionRequest` | `200 Vendor` | `VENDOR_NOT_FOUND`, `RECORD_ALREADY_ARCHIVED`, `OPTIMISTIC_LOCK_CONFLICT` |
| `POST /api/v1/vendors/{vendor_id}/restore` | Procurement user | `RecordVersionRequest` | `200 Vendor` | `VENDOR_NOT_FOUND`, `RECORD_NOT_ARCHIVED`, `OPTIMISTIC_LOCK_CONFLICT` |

1. `contacts` and `notes` are returned to a Procurement user and a Tenant Admin, and left out for every other caller. The list leaves them out for every caller. A caller who reads them gets an empty list and a null when the vendor has none.
2. A `client_approvals` key that names no client of the tenant, one that is not a UUID included, answers `422 CLIENT_REFERENCE_INVALID`.
3. `approval` filters with `client_id` only; `approval` alone answers `400 VALIDATION_FAILED`, and `client_id` alone lists the vendors that hold any status for that client.
4. A `trade_ids` entry that names no trade of the tenant, or newly names a retired one, answers `422 TRADE_REFERENCE_INVALID`. `trade_id` in the query finds the vendors that name the trade, retired or in use. An id repeated in `trade_ids` or `prequalification_document_ids` is kept once; the limits of the two lists count the entries of the body.
5. Two contacts of one vendor cannot share an email address ignoring case.

The trade list (§2.8):

| Route | Who | Request | Response | Errors |
| :--- | :--- | :--- | :--- | :--- |
| `GET /api/v1/trades` | Any member | Query `include_retired` (default false), `cursor`, `limit` | `200 TradePage`, ordered by name ignoring case | `INVALID_CURSOR` |
| `POST /api/v1/trades` (key) | Procurement approver, Tenant Admin | `TradeCreate`: `name`* | `201 Trade` | `TRADE_NAME_TAKEN` 409 |
| `PATCH /api/v1/trades/{trade_id}` | Procurement approver, Tenant Admin | `TradeUpdate`: `record_version`*, `name`* | `200 Trade` | `TRADE_NOT_FOUND` 404, `TRADE_NAME_TAKEN`, `OPTIMISTIC_LOCK_CONFLICT` |
| `POST /api/v1/trades/{trade_id}/retire` | Procurement approver, Tenant Admin | `RecordVersionRequest` | `200 Trade` | `TRADE_NOT_FOUND`, `TRADE_RETIRED` 409, `OPTIMISTIC_LOCK_CONFLICT` |
| `POST /api/v1/trades/{trade_id}/restore` | Procurement approver, Tenant Admin | `RecordVersionRequest` | `200 Trade` | `TRADE_NOT_FOUND`, `TRADE_NOT_RETIRED` 409, `OPTIMISTIC_LOCK_CONFLICT` |

### 4.8 Library

| Route | Who | Request | Response | Errors |
| :--- | :--- | :--- | :--- | :--- |
| `GET /api/v1/library/items` | Any member | Query `kind`, `department_id`, `client_id`, `title_prefix`, `expiring_before` (date), `include_retired` (default false), `cursor`, `limit` | `200 LibraryItemPage`, ordered by item id | `INVALID_CURSOR` |
| `POST /api/v1/library/items` (key) | An approver of `owning_department_id`, or a Tenant Admin | `LibraryItemCreate`: `kind`*, `owning_department_id`*, `client_id` (standing qualification only), `title`*, `summary`, `answer_text` (approved answer only), `valid_until` or `review_by` (exactly one)*, `document_version_ids` | `201 LibraryItem` with its first version | `DEPARTMENT_REFERENCE_INVALID` 422, `DEPARTMENTS_UNAVAILABLE` 503, `CLIENT_REFERENCE_INVALID`, `CLIENT_ARCHIVED` 422, `LIBRARY_VALIDITY_REQUIRED` 422, `LIBRARY_FIELD_INVALID` 422, `DOCUMENT_REFERENCE_INVALID`, `DOCUMENT_SCAN_PENDING`, `DOCUMENT_CHECK_UNAVAILABLE` |
| `GET /api/v1/library/items/{item_id}` | Any member | Path | `200 LibraryItem` with its current version | `LIBRARY_ITEM_NOT_FOUND` 404 |
| `GET /api/v1/library/items/{item_id}/versions` | Any member | Path; `cursor`, `limit` | `200 LibraryVersionPage`, newest first | `LIBRARY_ITEM_NOT_FOUND`, `INVALID_CURSOR` |
| `POST /api/v1/library/items/{item_id}/versions` (key) | An approver of the item's department, or a Tenant Admin | `LibraryVersionCreate`: `expected_version_no`*, `title`*, `summary`, `answer_text`, `valid_until` or `review_by`*, `document_version_ids` | `201 LibraryItem` with the new version | `LIBRARY_ITEM_NOT_FOUND`, `LIBRARY_ITEM_RETIRED` 409, `LIBRARY_VALIDITY_REQUIRED`, `LIBRARY_FIELD_INVALID`, `DOCUMENT_REFERENCE_INVALID`, `DOCUMENT_SCAN_PENDING`, `DOCUMENT_CHECK_UNAVAILABLE`, `OPTIMISTIC_LOCK_CONFLICT` |
| `POST /api/v1/library/items/{item_id}/retire` (key) | As above | `LibraryRetireRequest`: `expected_version_no`* | `201 LibraryItem` with the retiring version | `LIBRARY_ITEM_NOT_FOUND`, `LIBRARY_ITEM_RETIRED` 409, `OPTIMISTIC_LOCK_CONFLICT` |
| `POST /api/v1/library/items/{item_id}/restore` (key) | As above | `LibraryRetireRequest` | `201 LibraryItem` with the returning version | `LIBRARY_ITEM_NOT_FOUND`, `LIBRARY_ITEM_NOT_RETIRED` 409, `OPTIMISTIC_LOCK_CONFLICT` |
| `GET /api/v1/work-lists/library-expiry` | A department approver, or a Tenant Admin | `cursor`, `limit` | `200 LibraryExpiryPage`: items of the caller's approver departments (every department for a Tenant Admin) that are not retired and have expired or expire within the window of their kind (§2.4), soonest first | `INVALID_CURSOR` |

1. A retirement or a return copies the current version's title, summary, text, dates and documents into the new version, with `retired` set. No other write copies content forward (§4.8 item 9).
2. `summary` and `answer_text` are returned to every member, because the library serves the whole tenant. Their decryption happens on the detail and version reads only; a list carries titles and no summary.
3. `LIBRARY_FIELD_INVALID` answers a `client_id` on an item that is not a standing qualification, a standing qualification without one, or `answer_text` on an item that is not an approved answer.
4. A user route never sets `source_content_version_id`; only the promotion route does.
5. A `client_id` on a new item that names no client of the tenant answers `CLIENT_REFERENCE_INVALID`, and one that names an archived client answers `CLIENT_ARCHIVED`. Both are checked after the kind: a `client_id` on any kind but a standing qualification answers `LIBRARY_FIELD_INVALID`, as does `answer_text` on a version of any kind but an approved answer.
6. On a new item the service checks with the Catalog's department read that `owning_department_id` names a department of the tenant. An unknown department answers `422 DEPARTMENT_REFERENCE_INVALID`, and a Catalog that does not answer answers `503 DEPARTMENTS_UNAVAILABLE`, as on a client route. A repeat of the request's key answers the stored result without asking the Catalog. A department approver can name only a department where the approver level is held.
7. A library write runs its checks in this order: the item exists, the caller maintains it, the expected version number is current, the item is in the state the write needs. A stale number on a retired or an open item answers `409 OPTIMISTIC_LOCK_CONFLICT` with the current number.
8. A repeated id in `document_version_ids` is kept once, in the order of its first appearance. The limit of 20 counts the entries of the body. A body without `document_version_ids` names no documents.
9. The body of a new version is the whole content of that version. A `summary`, an `answer_text` or a `document_version_ids` the body leaves out is empty in the new version. Only a retirement and a return copy the previous version's content forward.

### 4.9 Privacy

| Route | Who | Request | Response | Errors |
| :--- | :--- | :--- | :--- | :--- |
| `POST /api/v1/privacy/contact-erasures` | Tenant Admin, with fresh authentication | `ContactPrivacyRequest`: `email`*, `basis`* (`data_subject_request` or `legal_instruction`), `reference`* (1 to 100 characters, naming no person) | `200 ContactErasureResult`: `erased`, the client and vendor ids whose contact was erased; an empty list when none matched | `VALIDATION_FAILED`, `FRESH_AUTHENTICATION_REQUIRED` 401, `OPTIMISTIC_LOCK_CONFLICT` |
| `POST /api/v1/privacy/contact-access-requests` | Tenant Admin, with fresh authentication | `ContactPrivacyRequest` | `200 ContactAccessResult`: each client and vendor naming the person, with its contact entry | `VALIDATION_FAILED`, `FRESH_AUTHENTICATION_REQUIRED` |

1. Both routes hash the address and read `contact_lookup` (§2.3). A privacy request is processed in the request. An erasure rewrites each record in a transaction of its own, as §2.3 item 4 states, so a failure part-way leaves the records already changed and a repeat finishes the rest. A record whose stored contacts cannot be opened, because the value is damaged, does not hold up the others: the erasure goes through every other record first and then answers `503 ENCRYPTION_UNAVAILABLE`. An access request changes nothing.
2. An access request decrypts only the matching records. Both routes write the request on the audit trail, as `privacy.contact_erasure` or `privacy.contact_access`, with the basis, the reference and the record ids, and no address. An entry lists at most 50 records. A request over more records writes several entries, which share the request's id and each carry `part` and `parts`. They are written in one transaction of their own before any record is read or changed, with the tenant as its target, so a request that fails afterwards still stands on the audit trail and a restore can replay it. Every part of an erasure also carries each keyed contact hash the lookup searched with, with its key version (Appendix A, S3-9). For a tenant whose lookup holds no hash, that is the hash under the key's latest version. An erasure also writes the `client.contact_erased` or `vendor.contact_erased` entry of each record it changed.

### 4.10 Mesh routes

The four routes of the Tender–Company Records contract (§4), mesh-only and tagged `Internal`, behave exactly as the contract states, and answer a malformed body with `422 VALIDATION_FAILED`:
- `POST /api/v1/internal/tenants/{tenant_id}/library/items` creates or finds the promoted item (§2.4 item 11), and stores the approver as `recorded_by_subject_id`.
- `POST /api/v1/internal/tenants/{tenant_id}/clients:match` reads `contact_lookup` for active clients.
- `GET /api/v1/internal/tenants/{tenant_id}/records` pages clients, then vendors, then library versions, each by id, the cursor naming the kind and the last id. Each page is read in one repeatable-read transaction and carries `restore_epoch` from it.
- `DELETE /api/v1/internal/tenants/{tenant_id}/records` runs the tenant deletion of §2.7.

1. A promotion answers `201` when it creates the item and `200` when an item for the source content version exists. A repeat of its key answers the stored status with the header `Idempotent-Replayed: true`, and the ids of the item as it stands. An empty `title` or `text` answers `422 VALIDATION_FAILED`. The owning department comes from the Tender Service's Section and is stored without a Catalog check.
2. The cursor of the records read is opaque to the caller.
3. A client match decides by the contact hash alone: it hashes the address under each key version present, reads the active clients with that hash and decrypts nothing.
4. A body that is not `application/json` on the promotion and match routes answers `415 UNSUPPORTED_MEDIA_TYPE`.

### 4.11 Error codes

| Code | Status | Meaning |
| :--- | :--- | :--- |
| `CLIENT_NOT_FOUND` | 404 | No such client in the tenant. |
| `CLIENT_NAME_TAKEN` | 409 | Another client of the tenant has the name, ignoring case. |
| `CLIENT_REFERENCE_INVALID` | 422 | A client id in the body names no client of the tenant. |
| `CLIENT_ARCHIVED` | 422 | A new standing qualification names an archived client. |
| `VENDOR_NOT_FOUND` | 404 | No such vendor in the tenant. |
| `VENDOR_NAME_TAKEN` | 409 | Another vendor of the tenant has the name, ignoring case. |
| `TRADE_NOT_FOUND` | 404 | No such trade in the tenant. |
| `TRADE_NAME_TAKEN` | 409 | Another trade of the tenant has the name, ignoring case. |
| `TRADE_REFERENCE_INVALID` | 422 | A trade id in the body names no trade of the tenant, or newly names a retired one. The problem lists the ids. |
| `TRADE_RETIRED` | 409 | The trade is already retired. |
| `TRADE_NOT_RETIRED` | 409 | The trade is not retired. |
| `TENANT_CLOSED` | 409 | The tenant has departed and its records were deleted. |
| `RECORD_ALREADY_ARCHIVED` | 409 | The client or vendor is already archived. |
| `RECORD_NOT_ARCHIVED` | 409 | The client or vendor is not archived. |
| `PACKAGING_RULES_INVALID` | 422 | The packaging rules do not match the `PackagingRules` shape. |
| `LIBRARY_ITEM_NOT_FOUND` | 404 | No such library item in the tenant. |
| `LIBRARY_VALIDITY_REQUIRED` | 422 | The version carries neither or both of a validity end and a review-by date. |
| `LIBRARY_FIELD_INVALID` | 422 | A field the item's kind does not take, or a required one it lacks. |
| `LIBRARY_ITEM_RETIRED` | 409 | The item is already retired. |
| `LIBRARY_ITEM_NOT_RETIRED` | 409 | The item is not retired. |
| `DEPARTMENT_REFERENCE_INVALID` | 422 | `owning_department_id` names no department of the tenant. |
| `DOCUMENT_REFERENCE_INVALID` | 422 | A named document version failed the document check. The problem lists the ids. |
| `DOCUMENT_SCAN_PENDING` | 409 | The malware scan of a named document version still runs. The problem lists the ids, and the caller repeats the request after the verdict. |
| `DOCUMENT_CHECK_UNAVAILABLE` | 503 | The Tender Service's document-version read did not answer. |
| `OPTIMISTIC_LOCK_CONFLICT` | 409 | The expected version is stale. The problem carries the current one. |
| `IDEMPOTENCY_KEY_IN_FLIGHT` | 409 | The same key is being processed. |
| `IDEMPOTENCY_KEY_REUSED` | 422 | The key was used with another request. |
| `FRESH_AUTHENTICATION_REQUIRED` | 401 | The privacy route needs a recent sign-in. |
| `VALIDATION_FAILED` | 400, or 422 on a mesh route | The body or a parameter is invalid. |
| `UNSUPPORTED_MEDIA_TYPE` | 415 | The body is not `application/json`. |
| `ENCRYPTION_UNAVAILABLE` | 503 | The encryption library failed a call the route needs (the engine unreachable or too slow, a refused role, a damaged stored value) or the tenant's key is absent (§6.2). |
| `DEPARTMENTS_UNAVAILABLE` | 503 | The Catalog did not answer and no department id is cached, or a new library item's department could not be checked. |
| `SERVICE_UNAVAILABLE` | 503 | The database did not answer. |
| `INTERNAL_ERROR` | 500 | An unexpected fault, a row-level security refusal included. |
| `INVALID_CURSOR` | 400 | The cursor is invalid. |
| `IDENTITY_MISSING` | 401 | A gateway or system-caller header is missing. |
| `ROLE_INSUFFICIENT` | 403 | The caller's role or department level does not allow the route. |
| `CALLER_NOT_ADMITTED` | 403 | The mesh identity is not on the route's allow-list. |
| `TENANT_PATH_MISMATCH` | 403 | The path tenant differs from `x-tenant-id`. |

### 4.12 Bodies

The schemas are in `company_records_openapi.yaml`. A `Client` carries `id`, `name`, `kind`, `sector`, `region`, `portal_url`, `packaging_rules`, `contacts`, `correspondence_addresses`, `archived_at`, `record_version`, `created_at` and `updated_at`. A `Vendor` carries `id`, `name`, `erp_reference`, `trades` (each with `id`, `name` and `retired`, by name), `client_approvals`, `prequalified_until`, `prequalification_document_ids`, `contacts`, `notes`, `archived_at`, `record_version`, `created_at` and `updated_at`. A `Trade` carries `id`, `name`, `retired_at`, `record_version`, `created_at` and `updated_at`. A `LibraryItem` carries the item's `id`, `kind`, `owning_department_id`, `client_id`, `source_content_version_id`, `source_tender_id`, `retired`, `expires_on`, `expired` and `version`, a `LibraryVersion`. A `LibraryVersion` carries `id`, `item_id`, `version_no`, `title`, `summary`, `answer_text`, `valid_until`, `review_by`, `document_version_ids`, `retired`, `recorded_by_subject_id` and `created_at`. A `Contact` carries `name`*, `email`*, `phone` and `role`. A `LibraryExpiryItem` carries `item_id`, `kind`, `owning_department_id`, `title`, `version_no`, `expires_on` and `expired`. In a `LibraryItemPage` each version leaves out `summary` and `answer_text`. `expired` is true when `expires_on` is before today in UTC.

## 5. Events

### 5.1 Events per write

The three events, their topic, envelope, fields and delivery are those of contract §3. Each write route enqueues one event in its transaction:

| Route | Event |
| :--- | :--- |
| Client create, update, archive, restore; a contact erasure that touches a client | `CompanyClientChanged` |
| Vendor create, update, archive, restore; a contact erasure that touches a vendor | `CompanyVendorChanged` |
| Library item create, version, retire, restore; a promotion that creates an item | `CompanyLibraryItemVersioned` |

A promotion that finds an existing item enqueues nothing. A change of the trade list enqueues nothing.

## 6. Security

### 6.1 Database and tenant isolation

1. The service owns one PostgreSQL database, `company_records`, reached through the platform pooler with platform-pgcommon in transaction mode.
2. Every tenant-scoped table has row-level security enabled and forced, with a `tenant_isolation` policy comparing `tenant_id` with the transaction-local `app.tenant_id`, which pgcommon sets from `x-tenant-id`, or from the path tenant on a mesh route, at the start of each transaction. `outbox_events` and `outbox_dead_letters` carry no tenant policy; `cr_app` inserts into them and reads only the ordering columns, and only `cr_relay` and `cr_tenant_delete` read whole rows or delete them. `pending_audit_entries` has row-level security forced, with the same tenant policy and a second policy that admits `cr_audit_drainer` to every row. `service_state` has no tenant and no policy.
3. Roles:

| Role | Login | Privileges |
| :--- | :--- | :--- |
| `cr_migrator` | Migration Job only, direct connection | Owns the schema; runs migrations. It is no superuser and creates no role. The platform's role setup creates the service's roles, makes `cr_migrator` a member of `cr_system`, so that the migration can hand it the claim functions, and grants `cr_tenant_delete` to `cr_app`. The migration lends `cr_system` CREATE on the schema for that step and takes it back. |
| `cr_app` | API pool | SELECT, INSERT, UPDATE on the tenant tables; DELETE on `contact_lookup`, `vendor_trade` and `idempotency_key`; INSERT on the two outbox tables and SELECT on the `ordering_key` and `published_at` columns of `outbox_events`, which platform-events reads to keep the order of a record's events; SELECT and INSERT on `pending_audit_entries`; SELECT on `service_state`; SELECT and INSERT only on `tenant_closure`. Member of `cr_tenant_delete` with `INHERIT FALSE`, used only through `SET LOCAL ROLE` by the deletion route. |
| `cr_relay` | Relay pool and the outbox-prune job | SELECT, UPDATE and DELETE on the outbox tables, and INSERT on `outbox_dead_letters`. Nothing on the tenant tables. |
| `cr_audit_drainer` | Audit delivery pool | SELECT, INSERT, UPDATE and DELETE on `pending_audit_entries`. Nothing else. |
| `cr_job` | CronJobs | SELECT on the tenant tables, `tenant_closure` included; INSERT and DELETE on `contact_lookup`; UPDATE on the `updated_at` column of `client` and `vendor`, which lets the re-hash job lock a record; DELETE on `idempotency_key`; EXECUTE on the claim functions. No row-level security bypass. |
| `cr_system` | No login | Bypasses row-level security. Owns the claim functions, which are `SECURITY DEFINER` and return tenant ids and keys only. |
| `cr_tenant_delete` | No login | SELECT and DELETE on every tenant table except `tenant_closure`, and on the outbox tables, with UPDATE on the `scheduled_at` column of `outbox_events`, which the events library's per-tenant purge needs to lock the rows; the version trigger admits a delete only under this role. |
| `cr_operator` | Restore runbook only | UPDATE on `service_state`. |

4. At start the service reads the role of each pool and refuses to start when it is not the role the pool expects, or when platform-audit's own checks find that `cr_app` cannot enqueue or `cr_audit_drainer` cannot read every tenant's entries.
5. A refusal by row-level security counts `security_events_total{event="tenancy_violation"}` and answers `500 INTERNAL_ERROR`; it pages (§7.4).

### 6.2 Encryption

1. Protected fields are sealed and opened by the platform encryption library (`platform-encryption`) under the tenant's erasure key, the key purpose `records`. The Tender Service creates and destroys the key. The service holds no document key. The mount and key name come from `TRANSIT_MOUNT` and `TRANSIT_ERASURE_KEY_TEMPLATE`, filled with the tenant id, the same values the Tender Service uses. The library owns the OpenBao login, the key derivation, the retry and the metrics.
2. A protected field set is one JSON object, sealed with the binding context `pe1:<tenant id>:<table>:<row id>`. The table is `client`, `vendor` or `library_item_version`. A library version's object holds the summary and text; a client's the contacts and addresses; a vendor's the contacts and notes. A value sealed for one row does not open under another row's context.
3. The service's OpenBao role allows `encrypt`, `decrypt`, `hmac` and a read of the key on the tenant keys, and the token renewal the library performs. It allows no key creation, rotation, deletion, configuration change or export.
4. A contact hash is the library's keyed hash of the trimmed, lower-cased address, stored with its key version prefix (`v<n>:`). A write hashes under the key's latest version. A match, an erasure and an access request hash the address under each key version present in the tenant's `contact_lookup` rows, normally one, and under the key's latest version (§2.3 item 2).
5. A key rotation changes the version used for new hashes and ciphertexts. Ciphertexts are never rewrapped; earlier versions stay decryptable until the key is destroyed. The platform trims no key version while a row of this service still carries it.
6. Sealing and hashing run before the database transaction opens, and no call to OpenBao runs inside a transaction.
7. A runtime failure of the library (the engine unreachable, a timeout, a refused policy, a protocol error, a misconfigured key, a cancelled call) answers `503 ENCRYPTION_UNAVAILABLE`. An absent tenant key counts `erasure_key_missing_total`, answers the same `503`, pages, and the runbook checks whether the tenant is departing before treating it as loss. A context mismatch and a damaged or tampered stored value answer the same `503` and are never repaired by a retry. An input the library refuses because the request's own value is invalid answers the route's validation error.
8. The timeout of one OpenBao attempt is `ENCRYPTION_TRANSIT_TIMEOUT`, set to 2 s in this service, above the library's default of 1 s (override recorded in §8.1). `ENCRYPTION_TRANSIT_RETRIES` keeps the library's default of one retry.
9. The restore epoch entry (§9.1) is read by the service from the OpenBao key-value store with its own small client, which logs in with the pod's Kubernetes service account, and is independent of the library. Open item B13 asks Platform for a key-value read with the same login in the encryption library, which replaces the client when it exists.

### 6.3 Mesh and network

AuthorizationPolicy on the `company-records` pods:

| Path | Methods | Principal |
| :--- | :--- | :--- |
| `/api/v1/*` except `/api/v1/internal/*` | Every method | The gateway |
| `/api/v1/internal/tenants/*/library/items`, `/api/v1/internal/tenants/*/clients:match`, `/api/v1/internal/tenants/*/records` | POST, POST, GET | `tender-app/tender-service` |
| `/api/v1/internal/tenants/*/records` | DELETE | `tender-app/tender-departure` |
| `/metrics` on port 9090 | GET | The metrics scraper |

Egress, through a default-deny NetworkPolicy:

| Destination | Reason |
| :--- | :--- |
| The database pooler; the database's direct address (migration Job only) | Reads, writes and migrations |
| OpenBao | Encryption and keyed hashing through the encryption library, a check of the key's configuration, the epoch entry at start |
| The Tender Service (`tender-app`, `tender-service`) | The document-version read (contract §5.1) |
| The Catalog | The department read for `TENDER_BD`, `PROCUREMENT` and `CONTRACTS` |
| Audit Log | The platform-audit delivery; the restore repair's read of a tenant's entries |
| SNS, STS and Glue endpoints | The outbox relay to `companyrecords.events`, and the event schemas the service needs at start |
| The Pushgateway | The CronJob metrics |
| The trace collector | Traces |

The principals come from chart values (`mesh.callers.gateway`, `mesh.callers.tenderService`, `mesh.callers.tenderDeparture`, `mesh.callers.metricsScraper`). The handler compares the mesh principal on each internal route as well and answers `403 CALLER_NOT_ADMITTED` to another.

## 7. Operations

### 7.1 Workloads

| Workload | Kind | Runs | ServiceAccount, database login |
| :--- | :--- | :--- | :--- |
| `company-records` | Deployment, 2 to 6 replicas | The API under `cr_app`; the platform-events outbox relay under `cr_relay`, a second pool; the platform-audit delivery under `cr_audit_drainer`, a third | `company-records` |
| `company-records-idempotency-prune` | CronJob, hourly | Claims expired `idempotency_key` rows through `claim_expired_idempotency_keys` and deletes them, 5,000 per run | `company-records`; `cr_job` |
| `company-records-outbox-prune` | CronJob, daily 03:00 UTC | Deletes published `outbox_events` rows older than 8 days. The audit delivery deletes each entry once Audit Log has accepted it | `company-records`; `cr_relay` |
| `company-records-contact-rehash` | CronJob, daily 04:00 UTC | Lists each tenant with the key versions present in its hashes through `claim_hash_key_versions`, reads each tenant key's latest version through the encryption library, and for each tenant behind it re-hashes each affected record (item 3); pushes `contact_hash_stale_tenants` (the tenants still behind after the run) | `company-records`; `cr_job` |
| `company-records-restore-repair` | Job, run by the restore runbook only | Lists the restored database's tenants, closed ones included, through `claim_tenants` (tenant ids only, executable by `cr_app`), then re-runs the tenant deletions and re-applies the contact erasures recorded after a restore point (§9.1 steps 4 and 5); reports `job_items_total{result}` | `company-records`; `cr_app`, with `SET LOCAL ROLE cr_tenant_delete` for a deletion |
| `company-records-migrate` | Helm `pre-install` and `pre-upgrade` Job | The platform-events and platform-audit migrations, then the service's own, which add the tenant policies and grants of the library tables. Its ServiceAccount and its NetworkPolicy are hooks ahead of it, so a first install has both | `company-records-migrator`; `cr_migrator` |

1. Every CronJob has `concurrencyPolicy: Forbid`, pushes `job_interval_seconds` and `job_stale_after_seconds` to the Pushgateway on every run and `job_last_success_timestamp_seconds` on success, and exits non-zero on failure.
2. A job under `cr_job` finds its tenants through a claim function, then sets `app.tenant_id` for each tenant it works on; it never reads two tenants in one transaction.
3. The re-hash job reads a record with its `record_version`, decrypts its contacts and hashes them under the latest key version outside any transaction. One transaction then locks the record and replaces its `contact_lookup` rows. The job raises no `record_version` and writes no event and no audit entry.
4. A tenant whose hashes all carry the latest key version is left alone. For a tenant behind, the job reads the records that hold a hash of another version in pages of 100, clients first, each kind in id order, each page in a transaction of the tenant. A record whose `record_version` has changed between its read and its lock is read again in a later pass, up to three passes, because an edit that leaves the contacts alone leaves the old hashes in place. A record still changing after the third pass leaves its tenant counted as behind. A tenant that is closed, before or during the run, is skipped and not counted.
5. A tenant whose call to OpenBao fails is counted as behind, and the run goes on to the next tenant. A record whose stored contacts cannot be opened, because the value is damaged, is passed over: the tenant's other records are re-hashed, and the tenant is counted as behind. The run ends with a failure when any tenant failed, so the failed Job alert fires, and the next run starts from the first tenant again. The job reports `rehashed`, `current`, `closed` and `behind` as `job_items_total{result}`, where the first counts records and the others count tenants. A tenant is `current` when it holds only the latest key version once the run is done with it, a tenant brought there included. The gauge `contact_hash_stale_tenants` is set only by a run that reached its end.
6. The restore repair reads the Tender Service's destruction register (contract v0.7 §5.3) and Audit Log's tenant entry read, `GET /api/v1/internal/audit/events` (AL-7). It reads one tenant at a time, with `tenant_id`, the restore point as `from`, the entry types it needs as repeated `entry_type`, and the keyset `cursor` to the end, as the role `iam-system` and the actor `00000000-0000-0000-0000-0000000000c1`. Audit Log answers `422 range_too_large` for an archived range too large to read in one request; the command then reads the range in halves. A failed read fails that tenant, and the run goes on to the next.
7. The restore repair refuses to start without `RESTORE_POINT` (RFC 3339), `TENDER_BASE_URL`, `AUDIT_LOG_BASE_URL`, `DATABASE_URL_FILE` and `OPENBAO_ADDR`. It stops before any change when the destruction register or the tenant list cannot be read. A tenant whose repair fails is reported and the run goes on; a deletion that spends its batch budget is retried up to three times. The Job exits failed when any tenant failed, and a re-run repeats only what is still missing. A re-applied erasure's audit entry names the service-account actor `00000000-0000-0000-0000-0000000000c1`, since no person made the request after the restore.

### 7.2 Caching

The tenant's department list from the Catalog's department read is cached in process: read through on a miss, fresh for 600 seconds, then served for up to 24 hours past expiry while the Catalog fails. It gives the resolved ids of `TENDER_BD`, `PROCUREMENT` and `CONTRACTS` and the check of a new library item's owning department. Nothing else is cached.

### 7.3 Failure handling

| Dependency | Failure | Behaviour |
| :--- | :--- | :--- |
| PostgreSQL | Down or a statement timeout (5 s) | `503 SERVICE_UNAVAILABLE`; readiness fails after 2 consecutive probe failures. |
| OpenBao | Down or a timeout (`ENCRYPTION_TRANSIT_TIMEOUT`, 2 s), one retry by the library | A read that would decrypt answers `503 ENCRYPTION_UNAVAILABLE`; a read that decrypts nothing (a list, a record for a member without contact rights) still answers. A write that encrypts, a match and a privacy request answer `503 ENCRYPTION_UNAVAILABLE`, and so does an edit, an archive or a restore of a client or a vendor that holds an encrypted object, because its answer shows the object. |
| Tender Service document read | `503`, 1 s timeout, one retry | `503 DOCUMENT_CHECK_UNAVAILABLE`, nothing written. |
| Tender Service document read | `401` or `403` | `503 DOCUMENT_CHECK_UNAVAILABLE`; counted on `peer_unmapped_errors_total`, which pages. |
| Catalog | Down | Cached ids are served for 24 hours past expiry. With no id at all, a route that needs Tender/BD, Procurement or Contracts membership, to allow the call or to decide whether a client's or vendor's contacts are shown, answers `503 DEPARTMENTS_UNAVAILABLE`. A caller whose tenant role already decides it needs no department read. A list shows no contact and needs none. A code the Catalog no longer knows is counted on `catalog_code_missing_total`, which opens a ticket. |
| SNS | Down | Events wait in `outbox_events`; the relay retries with the library's backoff. |
| Audit Log | Down | Entries wait in `pending_audit_entries`; delivery retries with the library's backoff. |
| Audit Log | An entry type it does not know yet | The entry waits and is retried without a limit until the type is registered. |
| Any peer | An answer that times out or breaks off while it is read | Counts as the peer being unavailable, with the retries and the answer of that case. |
| Any peer | An answer read as bytes that is longer than the call's size limit | Refused whole as too large and not retried, since a cut copy would pass for the answer. |

### 7.4 Observability

1. Logs, metrics and traces go through platform-gincommon. A log line carries the tenant, the route, the record id and the trace id, and never a contact, an address, a title, a summary or an answer text.
2. Service metrics, prefixed `tender_management_company_records_`: `security_events_total{event}`, `peer_unmapped_errors_total{dependency,code}`, `erasure_key_missing_total`, `catalog_code_missing_total{code}`, `contact_hash_stale_tenants` (pushed by the re-hash job), `document_check_refusals_total{reason}`, `idempotency_outcomes_total{result}`, `job_items_total{result}` and the other job metrics of §7.1. The counter of security events exists at 0 for each event name from the start, so the first event alerts. Each attempt at a call to the Tender Service, the Catalog or Audit Log's entry read is recorded on `platform_dependency_request_seconds` with the outcome `success` or `error`; an error is a peer that did not serve, and a refusal is an answer. The reasons of `document_check_refusals_total` are `not_found`, `purpose`, `deleted`, `quarantined`, `scan_blocked` and `scan_pending`. The platform libraries export the HTTP, dependency, outbox, audit-delivery and encryption metrics; the encryption library's calls to OpenBao appear as the dependency `openbao`. All of them share the one metric `platform_dependency_request_seconds`, and `CompanyRecordsKeyStoreUnavailable` reads its `openbao` series.
3. Objectives, over 30 days: availability 99.9 percent of user and mesh requests answer without a `5xx`; 99 percent of user reads answer within 300 ms; 99 percent of writes answer within 1 s, the document check included. The mesh records read and the deletion route are left out of the latency objectives.
4. The alert rules are in `company_records_alerts.yaml`, tested by `company_records_alerts_test.yaml`:

| Alert | Severity | Fires when | Runbook step |
| :--- | :--- | :--- | :--- |
| `CompanyRecordsAvailabilityFastBurn`, `...SlowBurn` | page, ticket | The availability budget burns 14.4x over 1 h and 5 m, or 6x over 6 h and 30 m | Check the database, OpenBao and recent deploys. |
| `CompanyRecordsReadLatencyFastBurn`, `...SlowBurn` | page, ticket | The read latency budget burns as above | Check slow queries and the database load. |
| `CompanyRecordsWriteLatencyFastBurn`, `...SlowBurn` | page, ticket | The write latency budget burns as above | Check the document-check latency and OpenBao. |
| `CompanyRecordsCrossTenantViolation` | page | Any tenancy violation in 5 minutes | Treat as a security incident. |
| `CompanyRecordsKeyStoreUnavailable` | page | Over 10 minutes, at least 10 OpenBao calls and more than half failing, for 5 minutes | Escalate to the platform team. |
| `CompanyRecordsErasureKeyMissing` | page | A decryption found the tenant's key absent in the last 10 minutes | Check whether the tenant is departing; otherwise escalate. |
| `CompanyRecordsPeerIdentityRefused` | page | The Tender Service answered `401` or `403` to the document check | Check the AuthorizationPolicy and the system-caller headers. |
| `CompanyRecordsDocumentCheckDegraded` | ticket | Over 10 minutes, at least 10 document checks and more than half failing, for 10 minutes. An answer about the document itself, a pending scan included, is not a failure | Check the Tender Service's health. |
| `CompanyRecordsCatalogCodeMissing` | ticket | The Catalog no longer knows `TENDER_BD`, `PROCUREMENT` or `CONTRACTS` | Align the configuration with the Catalog. |
| `CompanyRecordsOutboxStuck` | ticket | The oldest unpublished event is older than 5 minutes | Check SNS reachability and the relay logs. |
| `CompanyRecordsAuditDeliveryStuck` | ticket | The oldest undelivered audit entry is older than 15 minutes | Check Audit Log reachability. |
| `CompanyRecordsContactRehashBehind` | ticket | A tenant has held hashes under an earlier key version for 48 hours | Run the re-hash job by hand and read its log. |
| `CompanyRecordsJobStale` | ticket | A CronJob has not succeeded within its stale-after time | Read the job's last run. |
| `CompanyRecordsJobNeverSucceeded` | ticket | A CronJob has pushed an interval for more than two intervals and no success | Read the job's runs since the deploy. |
| `CompanyRecordsCronJobRunFailed` | ticket | Kubernetes reports a failed Job of a CronJob (the migration Job excluded) | Read the job's last run. |
| `CompanyRecordsPodRestarting` | ticket | A pod restarted more than 3 times in 30 minutes | Read the pod's logs and events. |

## 8. Deployment

### 8.1 Chart values and probes

| Chart value | Meaning | Default |
| :--- | :--- | :--- |
| `replicas.min`, `replicas.max` | The HorizontalPodAutoscaler bounds, on CPU at 70 percent and memory at 80 percent | `2`, `6` |
| `pdb.minAvailable` | PodDisruptionBudget | `1` |
| `resources.requests`, `resources.limits` | Per pod | `250m`/`256Mi`, `1`/`512Mi` until measured |
| `topologySpread` | Spread across availability zones | Zone, `maxSkew: 1` |
| `port`, `metricsPort` | The application port, which also serves the probes, and the metrics port | `8080`, `9090` |
| `database.urlFile`, `database.relayUrlFile`, `database.auditUrlFile`, `database.jobUrlFile`, `database.migrationUrlFile` | Mounted secret files: the pooler URLs of the API, relay, audit delivery and CronJob pools, and the direct URL of the migration Job. Each CronJob sets the variables of the relay and CronJob pools, which its binary requires together, and mounts only the file of the pool it uses | Per environment |
| `secrets.<credential>.secretName` | The Kubernetes Secret behind each mounted file, among them `openbaoCa`, the CA of OpenBao, which the API and the contact re-hash CronJob mount | `company-records-<name>` |
| `openbao.addr`, `openbao.caFile`, `openbao.authRole` | `OPENBAO_ADDR`, `OPENBAO_CA_FILE`, `OPENBAO_AUTH_ROLE`: OpenBao, the CA that issued its certificate and the service's Kubernetes auth role. The contact re-hash CronJob reads all three and the settings of the next row | Per environment |
| `env.APP_ENV`, `env.LOG_LEVEL` | `APP_ENV` (`local`, `dev`, `staging` or `prod`, required) and `LOG_LEVEL` (`debug`, `info`, `warn` or `error`; `debug` is refused in staging and production). Every workload reads both. `APP_ENV` `local` marks a developer's own stack, where the encryption library accepts a plain OpenBao address and a token file | `""`, `info` |
| `encryption.probeTenantId` | `ENCRYPTION_PROBE_TENANT_ID`: the tenant whose key the library's reachability check uses. None skips the key checks of the probe | Unset |
| `cronjobs.<name>.schedule`, `.suspend`, `.intervalSeconds`, `.staleAfterSeconds`, `.activeDeadlineSeconds`, `.credential` | The schedule in UTC, whether the CronJob is suspended, the interval pushed as `job_interval_seconds`, the staleness limit pushed as `job_stale_after_seconds`, the run's deadline and the pool credential it mounts | Per job of §7.1 |
| `transit.mount`, `transit.erasureKeyTemplate` | `TRANSIT_MOUNT`, `TRANSIT_ERASURE_KEY_TEMPLATE`: the transit mount and the tenant key name | As the Tender Service |
| `transit.timeout`, `transit.retries` | `ENCRYPTION_TRANSIT_TIMEOUT`, `ENCRYPTION_TRANSIT_RETRIES`: one OpenBao attempt and the library's retries. The timeout is 2 s, an override of the library's default of 1 s, held until a load test at 1 s shows the default holds | `2s`, `1` |
| `epoch.kvPath` | The restore epoch entry | `company-records/restore-epoch` |
| `tender.baseUrl`, `catalog.baseUrl`, `auditLog.baseUrl`, `pushgateway.url`, `otel.endpoint` | Peer addresses, each scheme and host with no path. `AUDIT_LOG_BASE_URL` is read by the audit delivery of platform-audit | Per environment |
| `events.topicArn` | `companyrecords.events` | Per environment |
| `freshAuthMaxAgeSeconds` | `FRESH_AUTH_MAX_AGE_SECONDS` | `900` |
| `shutdownGraceSeconds` | `SHUTDOWN_GRACE` | `25` |
| `mesh.callers.*` | The principals of §6.3 | Per environment |

1. Probes, on the application port:

| Probe | Path | Timing |
| :--- | :--- | :--- |
| Startup | `/healthz` | Every 2 s, up to 60 s |
| Liveness | `/healthz`, which checks no dependency | Every 10 s, 3 failures |
| Readiness | `/readyz`, one `SELECT 1` on the API pool within 1 s; OpenBao, the Catalog and the Tender Service are reported but never gate it | Every 5 s, 2 failures |

2. At start the service checks the pool roles (§6.1 item 4), checks through the encryption library that the transit key configuration is valid, reads the epoch entry from OpenBao and refuses to start while `service_state.restore_epoch` is below it, while the entry is missing or holds no valid epoch (it is never read as epoch 0) or while the key configuration check fails. The readiness probe additionally runs the library's reachability check and reports its result without gating readiness.
3. On the termination signal a pod fails readiness, waits 5 seconds, stops the relay and audit delivery from claiming, drains in-flight requests within `SHUTDOWN_GRACE` and exits.
4. The migration Job connects directly, bypassing the pooler, sets `lock_timeout` to 5 seconds, builds an index on a populated table with `CREATE INDEX CONCURRENTLY`, and changes a column by expand and contract over two releases (Tender HLD §19.3). Migrations are numbered up/down pairs and idempotent. A failed Job stops the rollout.
5. Configuration arrives as environment variables through the chart; secrets arrive as mounted files.
6. The service runs in namespace `tender-app` under ServiceAccount `company-records` (Tender HLD §19).

## 9. Restore and Departure

### 9.1 Restore runbook

1. Scale the `company-records` Deployment to zero and suspend its CronJobs, so nothing publishes or prunes during the restore.
2. Restore the database to the chosen point.
3. Read the OpenBao entry `company-records/restore-epoch`, the highest epoch ever published. Write one above it to the entry first, then set `service_state.restore_epoch` to the new value under `cr_operator`.
4. Run the `company-records-restore-repair` Job with the restore point. Only the Job and its NetworkPolicy are applied, so the Deployment and the CronJobs stay stopped. The Job re-runs every tenant deletion recorded after it. The tenants checked are those the Tender Service's destruction register lists as changed after the restore point, together with every tenant present in the restored database; a tenant is deleted again when the register lists its key as authorized or destroyed, or when Audit Log holds a `tenant.records_deleted` entry for it after the restore point. Each re-run records the tenant's closure again and deletes the tenant's rows and unpublished outbox rows (§2.7). It writes the audit entry only when Audit Log does not hold one for the tenant.
5. The same Job re-applies, for every tenant that is not closed, each contact erasure recorded after the restore point or in the hour before it, since a request recorded just before the point may have changed its records after it. An erasure that already took effect changes nothing. The Job reads the tenant's `privacy.contact_erasure` audit entries from Audit Log and runs each erasure by its stored keyed hashes, under the service's OpenBao role. The restored lookup may hold a key version the entry has no hash for, because the key was rotated between the restore point and the erasure. The Job then hashes the contacts of every client and vendor of the tenant under the recorded versions and compares them. Entries that carry the same hashes, such as the parts of one request, are applied once. A record whose stored contacts cannot be opened, because the value is damaged, is passed over: the Job goes on to the other records and entries of the tenant and reports the tenant as failed at the end. A re-applied erasure raises the `record_version`, enqueues the change event and writes the record's own audit entry, as the first one did. It writes no new `privacy.contact_erasure` entry.
6. Resume the Deployment and the CronJobs. Every event and records-read page now carries the new epoch. The Tender Service's consumer sees the higher epoch on the next event and resynchronises the tenant's copy (contract §3.1, §4.3).
7. Other changes made after the restore point are lost. The runbook lists them from the audit entries after the restore point, by record and action, and the Tenant Admins re-enter them.

### 9.2 Tenant departure

1. The Tender Service's departure job calls the deletion route at its destruction step 2 (Tender LLD §19.6), after the tenant's export if one was taken (contract §4.4).
2. The route's first transaction waits for the tenant's running writes, records the `tenant_closure` row and writes the audit entry `tenant.records_deleted`. It runs under `cr_app`. A repeat finds the row and writes neither again. The route then deletes the tenant's rows in the order of §2.7 under `SET LOCAL ROLE cr_tenant_delete`, in batches of 1,000 rows per table, each in its own transaction. The unpublished outbox events go in one transaction, by the events library's per-tenant purge; a purge that does not fit the budget is rolled back and tried again by the repeat, while the relay keeps publishing the backlog. It stops taking batches after 8 seconds, inside the Tender Service's 10 s call timeout. It answers `204` when no row is left and `503 SERVICE_UNAVAILABLE` with rows left, and the Tender Service's repeat resumes where it stopped. A repeat after completion answers `204`.
3. From the closure on, every write of the tenant's records answers `409 TENANT_CLOSED`, so nothing is encrypted after the key is gone.
4. The Tender Service destroys the tenant's erasure key afterwards. Any protected value left in a backup is unreadable from then.

## 10. Edge Cases

### 10.1 Domain and schema

| Case | Behaviour |
| :--- | :--- |
| A name reused by an archived client or vendor | Refused by the unique index; the person restores or renames the archived record. |
| A vendor approval naming a client later archived | Kept. The approval still applies to Tenders already with that client. |
| A standing qualification whose client is archived after the item was created | The item keeps its client and takes new versions, its retirement included. A new standing-qualification item cannot name the archived client. |
| A trade retired while vendors name it | The vendors keep it, and the trade filter still finds them. A vendor cannot newly name it. |
| A client's sector or region changed after a Tender took it | The Tender keeps the value it took. |
| A write racing the tenant's deletion | The write ends first and its rows are deleted, or it finds the closure and answers `409 TENANT_CLOSED`. |
| Two people version one item at once | The unique key accepts one `version_no`; the other answers a conflict. |
| Two promotions of one content version at once | The unique source content version accepts one item; the other reads it and answers its first version. |
| A contact erased | The encrypted object is rewritten, the hash deleted, `record_version` raised, and one event and one `client.contact_erased` or `vendor.contact_erased` audit entry written. The event carries no contact. |
| A rotation of the tenant's key | The daily re-hash job rewrites the tenant's hashes under the new key version; lookups hash under every version present meanwhile. |
| A point-in-time restore | The runbook sets the epoch above every epoch published. Versions continue from the restored rows. The Tender Service resynchronises from the records read. |
| The tenant's erasure key destroyed before deletion | Protected fields are unreadable. Names, kinds, dates and ids stay until the deletion route runs. |

### 10.2 API

| Case | Behaviour |
| :--- | :--- |
| An update that changes nothing | Answers `200` with the record; `record_version` does not move and no event or audit entry is written. |
| A name change that only changes case | Allowed: the unique index compares the tenant's other rows. |
| A vendor approval for a client archived later | Kept and returned. |
| A version naming a document already named by its previous version | Not checked again (§2.4 item 5). |
| The Tender Service down during a write naming a new document | `503 DOCUMENT_CHECK_UNAVAILABLE`, nothing written; the caller retries. |
| A promotion racing a user creating the same content | A user route cannot set the source content version, so only promotions compete, and the unique key decides. |
| An erasure for an address no record holds | `200` with an empty `erased` list, and the request's audit entry. |
| A member without contact rights reading a client | The record without `contacts` and `correspondence_addresses`. |

### 10.3 Operations

| Case | Behaviour |
| :--- | :--- |
| Two replicas run the outbox relay | Each claims rows with `SKIP LOCKED`; an event is published once by the library's claim, at least once to consumers. |
| A CronJob overlaps its next run | `concurrencyPolicy: Forbid` skips the next run; the stale-after alert catches a stuck run. |
| The Catalog renames a department code | The resolved id is unknown; a member of the renamed department is refused, the miss is counted, and a ticket opens. |
| OpenBao down during a client list | The list answers; contacts are not part of a list. |
| A restore of OpenBao itself | The platform's key-store restore runbook applies. If the epoch entry comes back lower than the database's `restore_epoch`, the runbook sets it to the database's value before the service starts. |
| A key destroyed early for one tenant | Reads of that tenant's protected fields answer `503 ENCRYPTION_UNAVAILABLE`, are counted and page; the departure deletion still runs. |
| A deletion interrupted mid-way | Rows already deleted stay deleted; the repeat continues in the same order, so no remaining row references a deleted one. |

## Appendix A — Design Decisions

| # | Decision | Options | Choice | Reason |
| :--- | :--- | :--- | :--- | :--- |
| S1-1 | Domain and schema scope | Records only; records with audit and outbox; records with the API | The three records, their states and tables, the contacts, `record_version`, `restore_epoch`, the outbox and the audit trail | The epoch and the audit trail shape the tables, so they are settled with them. Routes and events wait for stage 2. |
| S1-2 | Where the LLD lives | Beside the Tender docs; a folder per service | The stage drafts, DBML and specs in `Tender/company_records/` of the design repo, grouped with the Tender documents; the assembled LLD there too, mirrored to tender-hld-docs | Every service of the Tender subsystem is designed in one place. |
| S1-3 | Library storage | One table of versions, as 0.1; an item table and a version table | `library_item` and `library_item_version` | The item holds what never changes and the unique source content version that makes a repeated promotion find its item. A list of items reads one row each. |
| S1-4 | Contact lookup | Batch decryption, as 0.1; contacts in clear; a keyed hash | `contact_lookup` holds a keyed hash, made by the encryption library, of each lower-cased contact email of a client or a vendor, under the tenant's key | A client match is one indexed lookup with no decryption, and an erasure request finds a person among clients and vendors in one lookup. No address is stored in clear. |
| S1-5 | Encryption key | The tenant's erasure key; a key of the service's own | The tenant's erasure key (purpose `records`), used through the platform encryption library | Destroying it at departure makes this service's backups unreadable too, with one key per tenant to manage. The Tender Service's departure job keeps owning its destruction. |
| S1-6 | Library text | All encrypted, as 0.1; title in clear, body encrypted; all in clear | Title in clear; summary and approved-answer text encrypted | Lists sort and search by title. Promoted text can carry names from a Section. |
| S1-7 | Restore epoch | A one-row table raised by the runbook; a deployment value | `service_state.restore_epoch`; after a restore the runbook sets it to one above the highest epoch ever published, which it records outside the database | The value travels with the database, and an epoch already carried by events is never reused, even after a restore to a point before an earlier restore. |
| S1-8 | Library title | On the item; on each version | On each version; a rename is a new version | A sealed citation keeps the title it cited. |
| S1-9 | Vendor trades | Free text, as rev 0.1; a Domain Profile list; a list the tenant keeps in this service | A `trade` list per tenant, maintained by Procurement approvers and the Tenant Admin; a vendor names trades by id; free text goes into the notes | Business rule R25: vendors are filtered by trade when they are invited, which free text does not allow. A rename reaches every vendor at once. |
| S1-10 | Audit entry content | Ids, changed field names and a hash; full before and after | Ids, version, actor, action and the names of the changed fields; a SHA-256 of the new value for a clear field other than a library title | No contact, title or text reaches Audit Log, which keeps entries for years. |
| S1-11 | Audit hash of encrypted fields | Hash the value; hash the ciphertext; field name only | Field name only | A hash of a contact or a text can be reversed by guessing, which would undo an erasure. |
| S1-12 | Expiry warning window | One fixed window, as rev 0.1; fixed per kind; a tenant setting | Fixed per kind: 90 days for a certificate or a financial statement, 60 days for every other kind | Business rule R22: certificates and financial statements take longer to renew. No setting to manage. |
| S1-13 | Who maintains a library item | Any department approver; the owning department's approvers | An approver of the item's owning department, or the Tenant Admin | A department cannot change another department's material. |
| S1-14 | Tenant deletion | Delete through the ordinary roles; a deletion role | The deletion route deletes under a role of its own, in a fixed order and in batches, with the tenant's unpublished outbox rows, and the version trigger admits a delete only under that role | Versions are otherwise immutable, the foreign keys restrict, and the contract promises no event after the deletion. |
| S1-15 | Contact hash key version | Any key version; a pinned key version | The keyed hash names the key version it was made under; a rotation is followed by a re-hash of every contact (Appendix A, S3-8) | A hash made under a new key version never equals one made under the old. |
| S1-16 | Client sector and region | On the Tender only; on the client with an override per Tender | Optional `sector` and `region` on the client, carried by its change event; a Tender that names none of its own takes the client's | Business Decision 4: both move to the client record once the client register ships. They stay text of 1 to 64 characters, as on the Tender, until the Domain Profile provides the lists. |
| S1-17 | Writes of a departed tenant | Rely on the gateway; consume the departure event; a closure row | The deletion route first records a `tenant_closure` row, and every later insert or update of the tenant's records is refused | No record is created between the deletion and the destruction of the tenant's key. The service still consumes no event. |
| S2-1 | API and events scope | Routes only; routes, events and specs | The user routes, the privacy routes, the four mesh routes of the contract, the three events, idempotency storage and both specs | A team building the service needs the whole surface in one place. |
| S2-2 | Who sees contacts | Every member, as 0.1; maintainers and admins | A record's maintainers and the Tenant Admin, and the Contracts department for a client. Every other member reads the record without `contacts`, `correspondence_addresses` or `notes` | Contacts are named people, and a read by a member with no need of them leaves them out. Contracts corresponds with the client's contacts, so it reads them (business rule R26). Nothing is decrypted for a member who does not see them. |
| S2-3 | Privacy requests for contacts | Own routes; forwarded by the Tender Service; erasure only | `POST /api/v1/privacy/contact-erasures` and `POST /api/v1/privacy/contact-access-requests` in this service | Each service answers for the personal data it holds, and the two flows stay independent. |
| S2-4 | Idempotency storage | A Postgres table; the cache | An `idempotency_key` table written in the effect transaction | A replay and its effect can never disagree. |
| S2-5 | Spec layout | One OpenAPI and one AsyncAPI; a separate internal OpenAPI | `company_records_openapi.yaml` with the mesh routes tagged `Internal`, and `company_records_asyncapi.yaml` | One file per kind, beside the Tender specs. |
| S2-6 | A reused idempotency key | `409`, as contract 0.2 said; `422`, the platform convention | `422 IDEMPOTENCY_KEY_REUSED` on every route, the mesh route included, as contract §4.1 states | The platform HTTP library and the Tender Service answer `422`. |
| S2-7 | Vendor invitation history | Here; in the Tender Service | Stays in the Tender Service (`GET /api/v1/invitations?vendor_id=`) | Invitations are Tender records. |
| S2-8 | Library route bodies | As 0.1; without the item's fixed fields | A version body carries no kind, department, client or source, because they are fixed on the item (Appendix A, S1-3) | A field that cannot change is not offered. |
| S2-9 | Expiry work list window | A `horizon_days` parameter, as 0.1; fixed | Fixed per kind, 90 or 60 days (Appendix A, S1-12) | The route takes no window, so every department reads the same list. |
| S2-10 | Privacy request processing | A queued job; in the request | In the request. The request's audit entry is one transaction and each record an erasure changes is one transaction; an access request changes nothing | An address matches a handful of records at most, through one indexed lookup. A failure part-way leaves the records already changed, and a repeat finishes the rest. |
| S2-11 | Who a Tender/BD, Procurement or Contracts user is | Roles; department membership | A member, at any level, of the department the Catalog code `TENDER_BD`, `PROCUREMENT` or `CONTRACTS` resolves to, as the Tender Service defines them. A Tenant Admin holds `tenant_admin` or `tenant_owner` | One definition across the subsystem. |
| S2-12 | Idempotent replay | Store the full response; store it encrypted; store the status and record id | The key row keeps the status and the record id. A replay answers the original status with the record as it stands now, shaped for the caller, and `Idempotent-Replayed: true` | No encrypted text or contact sits in clear in the key table. |
| S2-13 | A version on a retired item | Accept it as a return; refuse it | `409 LIBRARY_ITEM_RETIRED`; an item returns only through the restore route, as in 0.1 | A return is always deliberate and audited as `library.returned`. |
| S2-14 | Privacy route fields and the HLD | Fields only; fields and the HLD route list | Both routes take `basis` and `reference`, as the Tender erasure route does, and HLD §5.5's Company Records row lists them | The two privacy flows record the same facts. |
| S2-15 | Idempotency key timing | Always in the effect transaction; always first with a lease | A route that calls a peer (the document check) writes the key first with a lease and completes it in the effect transaction; every other route writes it in the effect transaction | The platform rule the Tender Service follows. |
| S2-16 | Vendor trades in bodies and the filter | Names; ids; ids in and ids with names out | A vendor's body takes `trade_ids`; the record answers `trades` with each trade's id, name and `retired`; the list filters by `trade_id` | A rename never breaks a filter or a stored vendor, and a screen shows the names without a second read. |
| S2-17 | Key on the contact erasure | A key with stored ids; no key | No `Idempotency-Key`: a repeat finds no contact left, answers `200` with an empty `erased` list and writes its own request audit entry | The erasure is idempotent by its effect, and one stored id cannot rebuild a list of records. |
| S2-18 | Trade routes | A whole-list replace; a route per change | `GET` and `POST /api/v1/trades`, `PATCH /api/v1/trades/{trade_id}`, and `retire` and `restore` actions, by a Procurement approver or a Tenant Admin | Two people editing the list cannot overwrite each other, and each change is one audit entry. |
| S2-19 | Writes for a departed tenant | `404`; `403`; `409` | `409 TENANT_CLOSED` on every route that creates a record, the promotion route included, and on a change that meets the closure. A record already deleted answers its `404` | The records are gone and cannot return, and the caller can tell this from a conflict it can retry. |
| S2-20 | Owning department of a new library item | Accept any id; check it with the Catalog | The department read confirms that the id names a department of the tenant; an unknown one answers `422 DEPARTMENT_REFERENCE_INVALID`, and a Catalog outage `503 DEPARTMENTS_UNAVAILABLE` | An item owned by a department that does not exist shows on no department's expiry list. |
| S3-1 | Operations scope | Full operations; without alerts; assemble now | Jobs, security, caching, failure handling, observability with alert rules, deployment, the restore runbook and tenant departure; then the LLD is assembled | The service is deployable from its LLD alone. |
| S3-2 | Alert specification | A rules file with tests; a table in the LLD | `company_records_alerts.yaml` with Prometheus alert and recording rules and `company_records_alerts_test.yaml` checked by promtool | As the Tender Service; the rules are tested before they page anyone. |
| S3-3 | Cache | Catalog ids in process; lists in Valkey | The resolved `TENDER_BD`, `PROCUREMENT` and `CONTRACTS` department ids in process, 600 s with 24 h stale-if-error. Records are read from PostgreSQL every time | No Valkey dependency, and no cache shaped by contact visibility to invalidate. |
| S3-4 | LLD assembly | Tender-style structure; stage docs as chapters | One `company_records_service.md` with a table of contents, numbered sections, Appendix A decisions, Appendix B open items and a revision table | Same shape as the Tender Service LLD. |
| S3-5 | Where the highest published epoch is kept | An OpenBao key-value entry; the entry with a start-up check; the restore ticket | The OpenBao key-value entry `company-records/restore-epoch`, seeded at 1, written by the runbook before the database; the service refuses to start while `service_state.restore_epoch` is below it | The entry survives any database restore, and a forgotten runbook step stops the service instead of reusing an epoch. |
| S3-6 | Workloads | API with the relay inside and CronJobs; an API and a worker | Deployment `company-records` serves the API and runs the outbox relay and the audit delivery, each under a role of its own; CronJobs run the jobs. A restore holds both at zero replicas or suspended | The service consumes no events, so it needs no consumer worker; holding the Deployment holds publishing. |
| S3-7 | Database roles | One role; a role per workload | `cr_migrator`, `cr_app`, `cr_relay`, `cr_audit_drainer`, `cr_job`, `cr_system`, `cr_tenant_delete` and `cr_operator` | Each workload holds the least privilege it needs, and cross-tenant reads go through claim functions only. |
| S3-8 | Contact re-hash after a key rotation | On a rotation event; a daily comparison | A daily job compares each tenant key's latest version, read through the encryption library, with the versions in `contact_lookup`, decrypts each affected record's contacts and re-hashes them at the latest version. Until it finishes, a match, an erasure and an access request hash under every key version present and the key's latest, and search again when the versions moved | The platform rotates keys without an event, and no lookup misses during the window. |
| S3-9 | Erasure replay after a restore | A keyed hash in the audit entry; a manual re-filing | `privacy.contact_erasure` carries the keyed contact hash with its key version; the restore runbook re-applies each erasure recorded after the restore point | The hash cannot be reversed without the tenant key, is useless once the key is destroyed, and lets a restore honour every erasure. |
| S3-10 | Error codes shared with the Tender Service | Service-specific codes; aligned codes | `ENCRYPTION_UNAVAILABLE` for every runtime failure of the encryption library, as the Tender Service; `DOCUMENT_CHECK_UNAVAILABLE` for the document read, the code HLD §17.3 names | One code per failure across the subsystem. |
| S3-11 | Tenant deletion size | One transaction; batches | Batches of 1,000 rows per table in the stage 1 order, each in its own transaction, within an 8 s route budget; a repeat resumes | The route answers inside the Tender Service's 10 s call timeout, so two deletions never run at once, and a partial run leaves no row that references a deleted one. |
| S3-12 | Outbox rows of a deleted tenant | The events library's calls for both tables; the library's purge for the waiting events and a direct delete of the dead letters | The deletion route deletes the tenant's unpublished `outbox_events` rows with the library's per-tenant purge and its `outbox_dead_letters` rows directly, both under `cr_tenant_delete`. The direct delete is the one write to the library's outbox tables outside the library | The contract promises no event after the deletion. The library's discard of dead letters runs on the relay's own connection, outside the route's transaction and role. |
| S3-13 | Reading the restore epoch entry | Wait for a library read; a small client of the service's own | The service reads `company-records/restore-epoch` from the OpenBao key-value store with its own small client, logging in with the pod's Kubernetes service account. Open item B13 asks Platform for a key-value read with the same login in the encryption library, which replaces the client | The encryption library has no key-store read, and the start-up check needs the entry. |

### A.1 Changes from Tender LLD 0.1

Kept from Tender LLD 0.1 unchanged: the roles that maintain clients and vendors, archive and restore, case-insensitive unique names that cover archived rows, library retirement and return as new versions, expiry computed on read, the kind fixed for the life of an item, `recorded_by_subject_id` as the identifier of the person who recorded a version, and the vendor's active-register index.

Removed or changed from 0.1 in the domain and schema:
- The tenant-chain entries (`ClientArchived`, `ClientRestored`, `VendorArchived`, `VendorRestored`, `LibraryItemVersioned`, `LibraryItemArchived`, `LibraryItemRestored`, `PackagingRulesChanged`) are replaced by this service's audit trail.
- The Tender-side batch decryption of contacts is replaced by `contact_lookup`.
- Library maintenance is narrowed to the owning department's approvers (S1-13).
- The client of a standing qualification moves from the version to the item, fixed for its life.

Changed from 0.1 in the API:
- Client and vendor archive and restore take the expected `record_version` instead of an `Idempotency-Key` (§2.5 item 5).
- Limits follow stage 1: summary 2,000 (was 5,000), answer text 50,000 (was 20,000), notes 4,000 (was 5,000), `portal_url` 2,048 (was 500).
- `LIBRARY_SOURCE_INVALID` is gone, because a user route never sets a source. `LIBRARY_VERSION_INVALID` is split into `LIBRARY_ITEM_RETIRED` and `LIBRARY_ITEM_NOT_RETIRED`. A library item naming an unknown client answers `422 CLIENT_REFERENCE_INVALID` instead of `404 CLIENT_NOT_FOUND`, because the client is named in the body.
- A `LibraryItem` nests its version under `version` instead of flattening item and version fields.

## Appendix B — Open Items

| Id | Owner | What is open | Working assumption in this document | Sections |
| :--- | :--- | :--- | :--- | :--- |
| B1 | IAM (Audit Log) | ~~Registration of this service's audit entry types: the trade, client, vendor, library, privacy and tenant actions, each under `company_records.` (Tender HLD TND-Q62)~~ RESOLVED (rev 0.2 — IAM, 21 December: all 21 registered, Audit Log rev 0.54; four kept under `compliance_7y`, §2.6) | | §2.6 |
| B2 | Platform | ~~The platform-audit metric of the oldest undelivered entry~~ RESOLVED (rev 0.2: platform-audit 0.1.2 exports `platform_audit_oldest_pending_age_seconds`) | | §7.4 |
| B3 | Platform (passed on by IAM) | The gateway marks the two privacy routes for fresh authentication and injects `x-auth-time` (as the Tender Service's open item B2) | The gateway does both | §4.1, §4.9 |
| B4 | Platform | The OpenBao role for `company-records` (encrypt, decrypt, HMAC and read of the key on the tenant keys, token renewal, read of the epoch entry), its Kubernetes auth role, and the key-value entry `company-records/restore-epoch` seeded at 1 with its operator policy | Provisioned before the first deployment | §6.2, §8.1, §9.1 |
| B5 | Platform, Catalog | ~~Admission of `company-records` to the Catalog's department read~~ RESOLVED (rev 0.2 — Catalog Admin, 21 December); the SNS topic `companyrecords.events` with its subscription `companyrecords-tender-q` | Provisioned before the first deployment | §6.3, §5.1 |
| B6 | Tender Service | Admission of `company-records` to the Tender Service's document-version read, and the `PackagingRules` schema this service validates client rules against | The Tender Service admits it (Tender LLD §16.19) and keeps `PackagingRules` additive | §2.1, §4.5 |
| B7 | IAM (Audit Log) | ~~Admission of `company-records` to Audit Log's read of a tenant's entries by entry type and start time, which the Tender Service's restore already uses, for the restore repair~~ RESOLVED (rev 0.2 — IAM, 21 December: AL-5, AL-6 and AL-7 admitted with the role `iam-system`, §7.1) | | §6.3, §9.1 |
| B8 | Domain Profile | The lists of sectors and regions a client's values come from (business Decision 4) | Free text of 1 to 64 characters until the lists exist | §2.1 |
| B9 | Company Records | ~~Whether a client match confirms the contact by decrypting each matched client, or decides by the contact hash alone~~ RESOLVED (rev 0.2 — the hash alone; it is rewritten in the transaction that changes the contacts) | | §4.10 |
| B10 | Tender Service | ~~A read of its destruction register for the restore repair: the tenants whose erasure key was destroyed after a given time~~ RESOLVED (rev 0.2 — contract v0.7 §5.3: the Tender Service's mesh read `GET /api/v1/internal/key-destructions`, admitted to `company-records`) | | §9.1 |
| B11 | Platform | ~~The encryption library's request metric `platform_dependency_request_seconds` has the name of a metric that the events and audit libraries register with another help text, so its registration is refused~~ RESOLVED (rev 0.3 — platform-gincommon 2.13.0: the libraries share the metric, and the alert `CompanyRecordsKeyStoreUnavailable` reads its `openbao` series) | | §7.4 |
| B12 | Platform | ~~A purge of one tenant's rows in the events library's outbox tables~~ RESOLVED (rev 0.3 — platform-events 2.7.0 purges a tenant's unpublished events; dead letters keep the direct delete) | | §2.7, §9.2 |
| B13 | Platform | A key-value read in the encryption library, with the same Kubernetes service account login, for the restore epoch entry | The service reads the entry with its own small client. The library read replaces the client when it exists | §6.2, §9.1 |
| B14 | Company Records | Admission of the Email Intake Service to the client match route, with a contract of its own | Admitted with the first version of the Email Intake Service, which works without it | §4.10 |

## Revision history

| Version | Date | Change |
| :--- | :--- | :--- |
| 0.1 | 3 December 2026 | First version, assembled from three staged design passes (domain and schema; API and events; operations), each audited and rechecked after its fixes. Follows Tender HLD v0.15 and the Tender–Company Records contract v0.5. |
| 0.2 | 17 December 2026 | The business's answers: vendor trades come from a list the tenant keeps (§2.8, §3.9, §4.7), the expiry list looks 90 days ahead for certificates and financial statements (§2.4), the Contracts department sees client contacts (§4.6), and a client has an optional sector and region (§2.1, §3.2). A deleted tenant stays closed to writes (§2.7, §3.10, §9.2). Audit entries follow platform-audit 0.1.2: a tenant policy on its table, a delivery role of its own, entry types under `company_records.`, and no clean-up of delivered entries (§2.6, §6.1, §7.1). Encryption and keyed hashing use the platform encryption library under the tenant's erasure key, with a binding context per tenant, table and row, an OpenBao timeout of 2 s set through the library's timeout setting, and the 503 answer for every runtime failure of the library (§6.2, §7.3, §8.1). The library write routes all use a leased idempotency key, retire and restore included (§4.3). A contact erasure changes each record in a transaction of its own and can answer `409 OPTIMISTIC_LOCK_CONFLICT` (§2.3, §4.9). The promotion route's statuses, replay and body errors, and the client match by hash alone, are stated (§4.10). The contact re-hash reads a tenant's records in pages, reads a record again when its version changed, and fails the run when a tenant's key call failed; the chart values and the CronJob settings are listed (§7.1, §8.1, Appendix B). A new library item's owning department is checked with the Catalog (`DEPARTMENT_REFERENCE_INVALID`), a repeated document id is kept once, a library write checks the version number before the item's state, and a new version's body is its whole content (§2.4, §4.8). A privacy request is processed in the request, a restore epoch entry without a valid epoch is refused at start, tenant deletion deletes the tenant's unpublished outbox rows directly, and the service reads the epoch entry with its own OpenBao client (§2.3, §2.5, §2.7, §4.9, §6.2, §9.2). A promotion stores its owning department without a Catalog check, and the cached department read holds the tenant's whole department list (§4.10, §7.2). Open items B11 to B13 are added for Platform, and B9 and B10 are resolved; the restore repair reads the Tender Service's destruction register (§7.1, Appendix B). IAM registered the 21 audit entry types, four of them under `compliance_7y`, and admitted the service to Audit Log's write and tenant entry read and to the Catalog's department read, so B1, B7 and the Catalog part of B5 are resolved; the restore repair reads Audit Log one tenant at a time and checks the tenants of the destruction register and of the restored database (§2.6, §7.1, §9.1, Appendix B). Follows Tender HLD v0.24 and contract v0.7. |
| 0.3 | 21 December 2026 | A department that is not resolved has no members and no approvers (§4.1). A peer answer read as bytes that runs past its size limit is refused whole and not retried (§7.3). A contact erasure that the restore repair applies again is recorded with the service's actor and no person (§2.6). Tenant deletion removes the waiting events with the events library's per-tenant purge, which resolves B12 (§2.7, §9.2). The encryption library's calls to OpenBao are on the shared request metric, which resolves B11 (§7.4). |
| 0.4 | 24 December 2026 | A library item and a vendor's prequalification name a document only when its malware scan is clean. A document whose scan still runs answers `409 DOCUMENT_SCAN_PENDING` (§4.5, §4.7, §4.8, §4.11). Open item B14 covers the Email Intake Service's use of the client match. Follows Tender HLD v0.25 and contract v0.8. |
