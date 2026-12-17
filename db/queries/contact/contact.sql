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
