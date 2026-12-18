-- The keyed hashes of contact addresses (LLD §2.3, §3.3). Row-level security supplies the tenant; every query still
-- filters by it.

-- name: DeleteContactLookup :exec
DELETE FROM contact_lookup
WHERE tenant_id = sqlc.arg(tenant_id) AND record_kind = sqlc.arg(record_kind)::text AND COALESCE(client_id, vendor_id) = sqlc.arg(record_id)::uuid;

-- name: InsertContactLookup :exec
-- A client's hashes fill client_id and a vendor's fill vendor_id, as the table's check requires.
INSERT INTO contact_lookup (tenant_id, email_hmac, record_kind, client_id, vendor_id)
SELECT sqlc.arg(tenant_id)::uuid, h, sqlc.arg(record_kind)::text,
       CASE WHEN sqlc.arg(record_kind)::text = 'client' THEN sqlc.arg(record_id)::uuid END,
       CASE WHEN sqlc.arg(record_kind)::text = 'vendor' THEN sqlc.arg(record_id)::uuid END
FROM (SELECT DISTINCT unnest(sqlc.arg(hashes)::text[]) AS h) AS hashes;

-- name: ContactKeyVersions :many
-- The table's check makes every hash start with v and its key version.
SELECT DISTINCT substring(email_hmac FROM '^v([0-9]+):')::int AS key_version
FROM contact_lookup
WHERE tenant_id = sqlc.arg(tenant_id)
ORDER BY key_version;

-- name: FindContactRecords :many
-- The records that hold any of the hashes, clients before vendors, each kind in id order.
SELECT DISTINCT record_kind, COALESCE(client_id, vendor_id)::uuid AS record_id
FROM contact_lookup
WHERE tenant_id = sqlc.arg(tenant_id) AND email_hmac = ANY(sqlc.arg(hashes)::text[])
ORDER BY record_kind, record_id;
