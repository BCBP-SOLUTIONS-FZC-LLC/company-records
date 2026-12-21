-- The service's one state row (LLD §2.5, §3.1).

-- name: GetRestoreEpoch :one
SELECT restore_epoch FROM service_state WHERE id = 1;
