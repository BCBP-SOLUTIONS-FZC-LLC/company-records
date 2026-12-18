-- Vendors (LLD §3.4, §4.7). Row-level security supplies the tenant; every query still filters by it. A vendor is read
-- with its trades by name in the same statement, so a list never asks once per vendor.

-- name: InsertVendor :exec
INSERT INTO vendor (
  id, tenant_id, name, erp_reference, client_approvals, prequalified_until, prequalification_document_ids, archived_at, protected,
  record_version, created_at, updated_at
) VALUES (
  sqlc.arg(id), sqlc.arg(tenant_id), sqlc.arg(name), sqlc.narg(erp_reference), sqlc.arg(client_approvals)::jsonb, sqlc.narg(prequalified_until),
  sqlc.arg(document_ids)::text[]::uuid[], sqlc.narg(archived_at), sqlc.narg(protected), sqlc.arg(record_version), sqlc.arg(created_at), sqlc.arg(updated_at)
);

-- name: GetVendor :one
SELECT v.id, v.tenant_id, v.name, v.erp_reference, v.client_approvals, v.prequalified_until, v.prequalification_document_ids,
       v.archived_at, v.protected, v.record_version, v.created_at, v.updated_at,
       (SELECT COALESCE(jsonb_agg(jsonb_build_object('id', t.id, 'name', t.name, 'retired', t.retired_at IS NOT NULL)), '[]'::jsonb)
          FROM vendor_trade vt JOIN trade t ON t.tenant_id = vt.tenant_id AND t.id = vt.trade_id
         WHERE vt.tenant_id = v.tenant_id AND vt.vendor_id = v.id)::jsonb AS trades
FROM vendor v
WHERE v.tenant_id = sqlc.arg(tenant_id) AND v.id = sqlc.arg(id);

-- name: LockVendor :one
SELECT v.id, v.tenant_id, v.name, v.erp_reference, v.client_approvals, v.prequalified_until, v.prequalification_document_ids,
       v.archived_at, v.protected, v.record_version, v.created_at, v.updated_at,
       (SELECT COALESCE(jsonb_agg(jsonb_build_object('id', t.id, 'name', t.name, 'retired', t.retired_at IS NOT NULL)), '[]'::jsonb)
          FROM vendor_trade vt JOIN trade t ON t.tenant_id = vt.tenant_id AND t.id = vt.trade_id
         WHERE vt.tenant_id = v.tenant_id AND vt.vendor_id = v.id)::jsonb AS trades
FROM vendor v
WHERE v.tenant_id = sqlc.arg(tenant_id) AND v.id = sqlc.arg(id)
FOR UPDATE OF v;

-- name: UpdateVendor :execrows
-- Applies only to the row at the version before the change.
UPDATE vendor
SET name = sqlc.arg(name), erp_reference = sqlc.narg(erp_reference), client_approvals = sqlc.arg(client_approvals)::jsonb,
    prequalified_until = sqlc.narg(prequalified_until), prequalification_document_ids = sqlc.arg(document_ids)::text[]::uuid[],
    archived_at = sqlc.narg(archived_at), protected = sqlc.narg(protected), record_version = sqlc.arg(record_version), updated_at = sqlc.arg(updated_at)
WHERE tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(id) AND record_version = sqlc.arg(previous_version);

-- name: DeleteVendorTradesExcept :exec
DELETE FROM vendor_trade
WHERE tenant_id = sqlc.arg(tenant_id) AND vendor_id = sqlc.arg(vendor_id) AND trade_id <> ALL(sqlc.arg(trade_ids)::text[]::uuid[]);

-- name: InsertVendorTrades :exec
INSERT INTO vendor_trade (tenant_id, vendor_id, trade_id)
SELECT sqlc.arg(tenant_id), sqlc.arg(vendor_id), unnest(sqlc.arg(trade_ids)::text[]::uuid[])
ON CONFLICT DO NOTHING;

-- name: ListVendors :many
-- Name order is bytewise on the lower-cased name, so a page never depends on the database's collation. The prefix is
-- matched literally: the LIKE characters of the caller's text are escaped here. A client filter keeps the vendors that
-- hold a status for the client, and with a status, that one.
SELECT v.id, v.tenant_id, v.name, v.erp_reference, v.client_approvals, v.prequalified_until, v.prequalification_document_ids,
       v.archived_at, v.protected, v.record_version, v.created_at, v.updated_at,
       (SELECT COALESCE(jsonb_agg(jsonb_build_object('id', t.id, 'name', t.name, 'retired', t.retired_at IS NOT NULL)), '[]'::jsonb)
          FROM vendor_trade vt JOIN trade t ON t.tenant_id = vt.tenant_id AND t.id = vt.trade_id
         WHERE vt.tenant_id = v.tenant_id AND vt.vendor_id = v.id)::jsonb AS trades,
       (lower(v.name) COLLATE "C")::text AS name_key
FROM vendor v
WHERE v.tenant_id = sqlc.arg(tenant_id)
  AND (sqlc.arg(include_archived)::bool OR v.archived_at IS NULL)
  AND (sqlc.narg(prefix)::text IS NULL
       OR lower(v.name) LIKE replace(replace(replace(lower(sqlc.narg(prefix)::text), '\', '\\'), '%', '\%'), '_', '\_') || '%')
  AND (sqlc.narg(trade_id)::uuid IS NULL
       OR EXISTS (SELECT 1 FROM vendor_trade vt WHERE vt.tenant_id = v.tenant_id AND vt.vendor_id = v.id AND vt.trade_id = sqlc.narg(trade_id)::uuid))
  AND (sqlc.narg(client_id)::text IS NULL
       OR (jsonb_exists(v.client_approvals, sqlc.narg(client_id)::text)
           AND (sqlc.narg(approval)::text IS NULL OR v.client_approvals ->> sqlc.narg(client_id)::text = sqlc.narg(approval)::text)))
  AND (sqlc.narg(after_name)::text IS NULL
       OR (lower(v.name) COLLATE "C", v.id) > (sqlc.narg(after_name)::text COLLATE "C", sqlc.narg(after_id)::uuid))
ORDER BY lower(v.name) COLLATE "C", v.id
LIMIT sqlc.arg(row_limit);

-- name: ListVendorsAfter :many
-- Id order, archived vendors included and without trades: the records read of the Tender Service pages through every
-- vendor.
SELECT id, tenant_id, name, erp_reference, client_approvals, prequalified_until, prequalification_document_ids,
       archived_at, protected, record_version, created_at, updated_at
FROM vendor
WHERE tenant_id = sqlc.arg(tenant_id) AND (sqlc.narg(after_id)::uuid IS NULL OR id > sqlc.narg(after_id)::uuid)
ORDER BY id
LIMIT sqlc.arg(row_limit);

-- name: FindClientIDs :many
SELECT id FROM client
WHERE tenant_id = sqlc.arg(tenant_id) AND id = ANY(sqlc.arg(ids)::text[]::uuid[]);
