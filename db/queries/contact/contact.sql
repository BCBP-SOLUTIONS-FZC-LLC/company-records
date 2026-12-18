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

-- name: ClaimHashKeyVersions :many
-- The tenants after the given one that still hold hashes, with the key versions those carry (LLD §7.1 item 2). The claim
-- function reads across tenants and leaves a closed tenant out.
SELECT tenant_id::uuid AS tenant_id, key_versions::text[] AS key_versions
FROM claim_hash_key_versions(sqlc.narg(after)::uuid, sqlc.arg(page_size)::int);

-- name: ListStaleClients :many
-- The clients above after that hold a hash whose prefix is not the current key version's (LLD §7.1 item 4).
SELECT c.id, c.record_version, c.protected
FROM client c
JOIN (
  SELECT DISTINCT l.client_id
  FROM contact_lookup l
  WHERE l.tenant_id = sqlc.arg(tenant_id) AND l.client_id IS NOT NULL AND NOT starts_with(l.email_hmac, sqlc.arg(prefix)::text)
    AND (sqlc.narg(after)::uuid IS NULL OR l.client_id > sqlc.narg(after)::uuid)
  ORDER BY l.client_id
  LIMIT sqlc.arg(page_size)::int
) s ON s.client_id = c.id
WHERE c.tenant_id = sqlc.arg(tenant_id)
ORDER BY c.id;

-- name: ListStaleVendors :many
SELECT v.id, v.record_version, v.protected
FROM vendor v
JOIN (
  SELECT DISTINCT l.vendor_id
  FROM contact_lookup l
  WHERE l.tenant_id = sqlc.arg(tenant_id) AND l.vendor_id IS NOT NULL AND NOT starts_with(l.email_hmac, sqlc.arg(prefix)::text)
    AND (sqlc.narg(after)::uuid IS NULL OR l.vendor_id > sqlc.narg(after)::uuid)
  ORDER BY l.vendor_id
  LIMIT sqlc.arg(page_size)::int
) s ON s.vendor_id = v.id
WHERE v.tenant_id = sqlc.arg(tenant_id)
ORDER BY v.id;

-- name: LockClientVersion :one
-- The lock the re-hash holds while it replaces the client's hashes. It needs only the UPDATE grant on updated_at.
SELECT record_version FROM client WHERE tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(id) FOR UPDATE;

-- name: LockVendorVersion :one
SELECT record_version FROM vendor WHERE tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(id) FOR UPDATE;

-- name: FindContactRecords :many
-- The records that hold any of the hashes, clients before vendors, each kind in id order.
SELECT DISTINCT record_kind, COALESCE(client_id, vendor_id)::uuid AS record_id
FROM contact_lookup
WHERE tenant_id = sqlc.arg(tenant_id) AND email_hmac = ANY(sqlc.arg(hashes)::text[])
ORDER BY record_kind, record_id;
