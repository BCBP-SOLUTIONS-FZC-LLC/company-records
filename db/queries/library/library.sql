-- Library items and their versions (LLD §3.5, §3.6, §4.8). Row-level security supplies the tenant; every query still
-- filters by it. An entry is an item joined to one of its versions.

-- name: InsertLibraryItem :execrows
-- An item made for a source content version already holds it, and the insert adds nothing.
INSERT INTO library_item (
  id, tenant_id, kind, owning_department_id, client_id, source_content_version_id, source_tender_id, created_at, updated_at
) VALUES (
  sqlc.arg(id), sqlc.arg(tenant_id), sqlc.arg(kind), sqlc.arg(owning_department_id), sqlc.narg(client_id),
  sqlc.narg(source_content_version_id), sqlc.narg(source_tender_id), sqlc.arg(created_at), sqlc.arg(created_at)
)
ON CONFLICT (tenant_id, source_content_version_id) DO NOTHING;

-- name: InsertLibraryVersion :exec
INSERT INTO library_item_version (
  id, tenant_id, item_id, version_no, title, valid_until, review_by, document_version_ids, retired, recorded_by_subject_id,
  protected, created_at
) VALUES (
  sqlc.arg(id), sqlc.arg(tenant_id), sqlc.arg(item_id), sqlc.arg(version_no), sqlc.arg(title), sqlc.narg(valid_until),
  sqlc.narg(review_by), sqlc.arg(document_ids)::text[]::uuid[], sqlc.arg(retired), sqlc.arg(recorded_by_subject_id),
  sqlc.narg(protected), sqlc.arg(created_at)
);

-- name: GetLibraryItem :one
SELECT sqlc.embed(i), sqlc.embed(v)
FROM library_item i
JOIN library_item_version v ON v.tenant_id = i.tenant_id AND v.item_id = i.id AND v.version_no = i.current_version_no
WHERE i.tenant_id = sqlc.arg(tenant_id) AND i.id = sqlc.arg(id);

-- name: LockLibraryItem :one
SELECT id, tenant_id, kind, owning_department_id, client_id, source_content_version_id, source_tender_id,
       current_version_no, retired, current_expires_on, created_at, updated_at
FROM library_item
WHERE tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(id)
FOR UPDATE;

-- name: GetLibraryItemBySource :one
SELECT sqlc.embed(i), sqlc.embed(v)
FROM library_item i
JOIN library_item_version v ON v.tenant_id = i.tenant_id AND v.item_id = i.id AND v.version_no = 1
WHERE i.tenant_id = sqlc.arg(tenant_id) AND i.source_content_version_id = sqlc.arg(source_content_version_id);

-- name: GetLibraryVersion :one
SELECT sqlc.embed(i), sqlc.embed(v)
FROM library_item_version v
JOIN library_item i ON i.tenant_id = v.tenant_id AND i.id = v.item_id
WHERE v.tenant_id = sqlc.arg(tenant_id) AND v.id = sqlc.arg(id);

-- name: ListLibraryItems :many
-- Item id order. The title prefix is matched literally against the current title: the LIKE characters of the caller's
-- text are escaped here.
SELECT sqlc.embed(i), sqlc.embed(v)
FROM library_item i
JOIN library_item_version v ON v.tenant_id = i.tenant_id AND v.item_id = i.id AND v.version_no = i.current_version_no
WHERE i.tenant_id = sqlc.arg(tenant_id)
  AND (sqlc.narg(kind)::text IS NULL OR i.kind::text = sqlc.narg(kind)::text)
  AND (sqlc.narg(department_id)::uuid IS NULL OR i.owning_department_id = sqlc.narg(department_id)::uuid)
  AND (sqlc.narg(client_id)::uuid IS NULL OR i.client_id = sqlc.narg(client_id)::uuid)
  AND (sqlc.narg(prefix)::text IS NULL
       OR lower(v.title) LIKE replace(replace(replace(lower(sqlc.narg(prefix)::text), '\', '\\'), '%', '\%'), '_', '\_') || '%')
  AND (sqlc.narg(expiring_before)::date IS NULL OR i.current_expires_on < sqlc.narg(expiring_before)::date)
  AND (sqlc.arg(include_retired)::bool OR NOT i.retired)
  AND (sqlc.narg(after_id)::uuid IS NULL OR i.id > sqlc.narg(after_id)::uuid)
ORDER BY i.id
LIMIT sqlc.arg(row_limit);

-- name: ListLibraryVersions :many
SELECT id, tenant_id, item_id, version_no, title, valid_until, review_by, document_version_ids, retired,
       recorded_by_subject_id, protected, created_at
FROM library_item_version
WHERE tenant_id = sqlc.arg(tenant_id) AND item_id = sqlc.arg(item_id)
  AND (sqlc.narg(before_no)::int IS NULL OR version_no < sqlc.narg(before_no)::int)
ORDER BY version_no DESC
LIMIT sqlc.arg(row_limit);

-- name: ListLibraryVersionsAfter :many
-- Version id order across the tenant's items, retired versions and retired items included: the records read of the
-- Tender Service pages through every version.
SELECT sqlc.embed(i), sqlc.embed(v)
FROM library_item_version v
JOIN library_item i ON i.tenant_id = v.tenant_id AND i.id = v.item_id
WHERE v.tenant_id = sqlc.arg(tenant_id) AND (sqlc.narg(after_id)::uuid IS NULL OR v.id > sqlc.narg(after_id)::uuid)
ORDER BY v.id
LIMIT sqlc.arg(row_limit);

-- name: ListLibraryExpiring :many
-- An item is listed from the first day of its window: the window of a kind in long_kinds is long_days, and of every
-- other kind short_days. A caller who reads every department sets all_departments.
SELECT sqlc.embed(i), sqlc.embed(v)
FROM library_item i
JOIN library_item_version v ON v.tenant_id = i.tenant_id AND v.item_id = i.id AND v.version_no = i.current_version_no
WHERE i.tenant_id = sqlc.arg(tenant_id)
  AND NOT i.retired
  AND (sqlc.arg(all_departments)::bool OR i.owning_department_id = ANY(sqlc.arg(department_ids)::text[]::uuid[]))
  AND i.current_expires_on <= sqlc.arg(today)::date
      + (CASE WHEN i.kind::text = ANY(sqlc.arg(long_kinds)::text[]) THEN sqlc.arg(long_days)::int ELSE sqlc.arg(short_days)::int END)
  AND (sqlc.narg(after_on)::date IS NULL OR (i.current_expires_on, i.id) > (sqlc.narg(after_on)::date, sqlc.narg(after_id)::uuid))
ORDER BY i.current_expires_on, i.id
LIMIT sqlc.arg(row_limit);
