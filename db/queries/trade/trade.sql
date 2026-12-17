-- Trades (LLD §3.9, §4.7). Row-level security supplies the tenant; every query still filters by it.

-- name: InsertTrade :exec
INSERT INTO trade (id, tenant_id, name, retired_at, record_version, created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(tenant_id), sqlc.arg(name), sqlc.narg(retired_at), sqlc.arg(record_version), sqlc.arg(created_at), sqlc.arg(updated_at));

-- name: GetTrade :one
SELECT id, tenant_id, name, retired_at, record_version, created_at, updated_at
FROM trade
WHERE tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(id);

-- name: LockTrade :one
SELECT id, tenant_id, name, retired_at, record_version, created_at, updated_at
FROM trade
WHERE tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(id)
FOR UPDATE;

-- name: UpdateTrade :execrows
-- Applies only to the row at the version before the change.
UPDATE trade
SET name = sqlc.arg(name), retired_at = sqlc.narg(retired_at), record_version = sqlc.arg(record_version), updated_at = sqlc.arg(updated_at)
WHERE tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(id) AND record_version = sqlc.arg(previous_version);

-- name: ListTrades :many
-- Name order is bytewise on the lower-cased name, so a page never depends on the database's collation.
SELECT id, tenant_id, name, retired_at, record_version, created_at, updated_at,
       (lower(name) COLLATE "C")::text AS name_key
FROM trade
WHERE tenant_id = sqlc.arg(tenant_id)
  AND (sqlc.arg(include_retired)::bool OR retired_at IS NULL)
  AND (sqlc.narg(after_name)::text IS NULL
       OR (lower(name) COLLATE "C", id) > (sqlc.narg(after_name)::text COLLATE "C", sqlc.narg(after_id)::uuid))
ORDER BY lower(name) COLLATE "C", id
LIMIT sqlc.arg(row_limit);

-- name: FindTrades :many
SELECT id, tenant_id, name, retired_at, record_version, created_at, updated_at
FROM trade
WHERE tenant_id = sqlc.arg(tenant_id) AND id = ANY(sqlc.arg(ids)::text[]::uuid[])
ORDER BY id;

-- name: LockTradesShared :many
-- The rows are locked in id order, so two writers naming trades in any order never wait on each other in a cycle.
SELECT id, tenant_id, name, retired_at, record_version, created_at, updated_at
FROM trade
WHERE tenant_id = sqlc.arg(tenant_id) AND id = ANY(sqlc.arg(ids)::text[]::uuid[])
ORDER BY id
FOR SHARE;
