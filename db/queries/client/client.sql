-- Clients (LLD §3.2, §4.6). Row-level security supplies the tenant; every query still filters by it.

-- name: InsertClient :exec
INSERT INTO client (
  id, tenant_id, name, kind, sector, region, portal_url, packaging_rules, archived_at, protected, record_version, created_at, updated_at
) VALUES (
  sqlc.arg(id), sqlc.arg(tenant_id), sqlc.arg(name), sqlc.arg(kind), sqlc.narg(sector), sqlc.narg(region), sqlc.narg(portal_url),
  sqlc.narg(packaging_rules), sqlc.narg(archived_at), sqlc.narg(protected), sqlc.arg(record_version), sqlc.arg(created_at), sqlc.arg(updated_at)
);

-- name: GetClient :one
SELECT id, tenant_id, name, kind, sector, region, portal_url, packaging_rules, archived_at, protected, record_version, created_at, updated_at
FROM client
WHERE tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(id);

-- name: LockClient :one
SELECT id, tenant_id, name, kind, sector, region, portal_url, packaging_rules, archived_at, protected, record_version, created_at, updated_at
FROM client
WHERE tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(id)
FOR UPDATE;

-- name: LockClientShared :one
SELECT id, tenant_id, name, kind, sector, region, portal_url, packaging_rules, archived_at, protected, record_version, created_at, updated_at
FROM client
WHERE tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(id)
FOR SHARE;

-- name: UpdateClient :execrows
-- Applies only to the row at the version before the change.
UPDATE client
SET name = sqlc.arg(name), kind = sqlc.arg(kind), sector = sqlc.narg(sector), region = sqlc.narg(region), portal_url = sqlc.narg(portal_url),
    packaging_rules = sqlc.narg(packaging_rules), archived_at = sqlc.narg(archived_at), protected = sqlc.narg(protected),
    record_version = sqlc.arg(record_version), updated_at = sqlc.arg(updated_at)
WHERE tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(id) AND record_version = sqlc.arg(previous_version);

-- name: ListClients :many
-- Name order is bytewise on the lower-cased name, so a page never depends on the database's collation. The prefix is
-- matched literally: the LIKE characters of the caller's text are escaped here.
SELECT id, tenant_id, name, kind, sector, region, portal_url, packaging_rules, archived_at, protected, record_version, created_at, updated_at,
       (lower(name) COLLATE "C")::text AS name_key
FROM client
WHERE tenant_id = sqlc.arg(tenant_id)
  AND (sqlc.narg(kind)::text IS NULL OR kind = sqlc.narg(kind)::text)
  AND (sqlc.arg(include_archived)::bool OR archived_at IS NULL)
  AND (sqlc.narg(prefix)::text IS NULL
       OR lower(name) LIKE replace(replace(replace(lower(sqlc.narg(prefix)::text), '\', '\\'), '%', '\%'), '_', '\_') || '%')
  AND (sqlc.narg(after_name)::text IS NULL
       OR (lower(name) COLLATE "C", id) > (sqlc.narg(after_name)::text COLLATE "C", sqlc.narg(after_id)::uuid))
ORDER BY lower(name) COLLATE "C", id
LIMIT sqlc.arg(row_limit);

-- name: ListClientsAfter :many
-- Id order, archived clients included: the records read of the Tender Service pages through every client.
SELECT id, tenant_id, name, kind, sector, region, portal_url, packaging_rules, archived_at, protected, record_version, created_at, updated_at
FROM client
WHERE tenant_id = sqlc.arg(tenant_id) AND (sqlc.narg(after_id)::uuid IS NULL OR id > sqlc.narg(after_id)::uuid)
ORDER BY id
LIMIT sqlc.arg(row_limit);
