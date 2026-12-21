-- Idempotency keys (LLD §3.8, §4.3). Row-level security supplies the tenant; every query still filters by it.

-- name: InsertIdempotencyKey :one
-- A concurrent duplicate waits on the primary key, then inserts nothing and reads the committed row.
INSERT INTO idempotency_key (tenant_id, idempotency_key, fingerprint, response_status, result_id, lease_until, expires_at)
VALUES (
  sqlc.arg(tenant_id), sqlc.arg(idempotency_key), sqlc.arg(fingerprint), sqlc.narg(response_status), sqlc.narg(result_id),
  sqlc.narg(lease_until), sqlc.arg(expires_at)
)
ON CONFLICT (tenant_id, idempotency_key) DO NOTHING
RETURNING idempotency_key;

-- name: GetIdempotencyKey :one
SELECT fingerprint, response_status, result_id, lease_until
FROM idempotency_key
WHERE tenant_id = sqlc.arg(tenant_id) AND idempotency_key = sqlc.arg(idempotency_key);

-- name: LockIdempotencyKey :one
SELECT fingerprint, response_status, result_id, lease_until
FROM idempotency_key
WHERE tenant_id = sqlc.arg(tenant_id) AND idempotency_key = sqlc.arg(idempotency_key)
FOR UPDATE;

-- name: TakeOverIdempotencyKey :execrows
-- A repeat that arrives after the lease passed takes the request over.
UPDATE idempotency_key SET lease_until = sqlc.arg(lease_until)
WHERE tenant_id = sqlc.arg(tenant_id) AND idempotency_key = sqlc.arg(idempotency_key) AND response_status IS NULL;

-- name: CompleteIdempotencyKey :execrows
UPDATE idempotency_key
SET response_status = sqlc.arg(response_status), result_id = sqlc.narg(result_id), lease_until = NULL
WHERE tenant_id = sqlc.arg(tenant_id) AND idempotency_key = sqlc.arg(idempotency_key) AND response_status IS NULL;

-- name: ReleaseIdempotencyKey :exec
-- A failed first attempt gives its leased row back, so a retry runs from the start.
DELETE FROM idempotency_key
WHERE tenant_id = sqlc.arg(tenant_id) AND idempotency_key = sqlc.arg(idempotency_key) AND response_status IS NULL;

-- name: ClaimExpiredIdempotencyKeys :many
-- The prune job's claim (LLD §7.1), across tenants.
SELECT tenant_id::uuid AS tenant_id, idempotency_key::text AS idempotency_key
FROM claim_expired_idempotency_keys(sqlc.arg(batch)::int);

-- name: DeleteIdempotencyKeys :execrows
-- The keys of one tenant a claim returned. Only rows still expired go, so a key renewed since the claim stays.
DELETE FROM idempotency_key
WHERE tenant_id = sqlc.arg(tenant_id) AND idempotency_key = ANY(sqlc.arg(keys)::text[]) AND expires_at < now();
