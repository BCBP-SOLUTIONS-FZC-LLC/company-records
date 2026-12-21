-- The closure and the deletion of a tenant's rows (LLD §2.7, §3.10, §9.2). A batch deletes the rows it selects of one
-- tenant and answers how many went. The outbox tables belong to the platform library and are not part of this schema;
-- the store deletes their unpublished rows itself.

-- name: SetLockTimeout :one
-- Sets the lock wait of the transaction.
SELECT set_config('lock_timeout', sqlc.arg(timeout)::text, true)::text;

-- name: LockTenantWrites :exec
-- The exclusive side of the lock every write of the tenant holds shared (LLD §3.10).
SELECT pg_advisory_xact_lock(tenant_lock_key(sqlc.arg(tenant_id)::uuid));

-- name: ClaimTenants :many
-- The tenants after the given one that hold a record or a closure row, closed ones included. The claim function reads
-- across tenants (LLD §9.1 step 4).
SELECT tenant_id::uuid AS tenant_id FROM claim_tenants(sqlc.narg(after)::uuid, sqlc.arg(page_size)::int);

-- name: TenantClosed :one
SELECT EXISTS (SELECT 1 FROM tenant_closure WHERE tenant_id = sqlc.arg(tenant_id));

-- name: InsertClosure :execrows
INSERT INTO tenant_closure (tenant_id, closed_at) VALUES (sqlc.arg(tenant_id), sqlc.arg(closed_at))
ON CONFLICT (tenant_id) DO NOTHING;

-- name: DeleteLibraryVersionsBatch :execrows
DELETE FROM library_item_version
WHERE id IN (SELECT v.id FROM library_item_version v WHERE v.tenant_id = sqlc.arg(tenant_id) LIMIT sqlc.arg(row_limit));

-- name: DeleteLibraryItemsBatch :execrows
DELETE FROM library_item
WHERE id IN (SELECT i.id FROM library_item i WHERE i.tenant_id = sqlc.arg(tenant_id) LIMIT sqlc.arg(row_limit));

-- name: DeleteContactHashesBatch :execrows
DELETE FROM contact_lookup
WHERE ctid IN (SELECT c.ctid FROM contact_lookup c WHERE c.tenant_id = sqlc.arg(tenant_id) LIMIT sqlc.arg(row_limit));

-- name: DeleteVendorTradesBatch :execrows
DELETE FROM vendor_trade
WHERE (tenant_id, vendor_id, trade_id) IN (
  SELECT t.tenant_id, t.vendor_id, t.trade_id FROM vendor_trade t WHERE t.tenant_id = sqlc.arg(tenant_id) LIMIT sqlc.arg(row_limit));

-- name: DeleteClientsBatch :execrows
DELETE FROM client
WHERE id IN (SELECT c.id FROM client c WHERE c.tenant_id = sqlc.arg(tenant_id) LIMIT sqlc.arg(row_limit));

-- name: DeleteVendorsBatch :execrows
DELETE FROM vendor
WHERE id IN (SELECT v.id FROM vendor v WHERE v.tenant_id = sqlc.arg(tenant_id) LIMIT sqlc.arg(row_limit));

-- name: DeleteTradesBatch :execrows
DELETE FROM trade
WHERE id IN (SELECT t.id FROM trade t WHERE t.tenant_id = sqlc.arg(tenant_id) LIMIT sqlc.arg(row_limit));

-- name: DeleteIdempotencyKeysBatch :execrows
DELETE FROM idempotency_key
WHERE (tenant_id, idempotency_key) IN (
  SELECT k.tenant_id, k.idempotency_key FROM idempotency_key k WHERE k.tenant_id = sqlc.arg(tenant_id) LIMIT sqlc.arg(row_limit));
