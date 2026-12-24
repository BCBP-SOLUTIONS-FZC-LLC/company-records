# POST and GET /api/v1/library/items/{item_id}/versions (LLD §4.8, §3.6): a new version replaces the content as a whole, a
# stale expected_version_no answers 409 with the number now current, the same key replays, documents the item already holds
# are not checked again, and the version list runs newest first with its summary. Every title carries this run's tag and
# the department is this file's own.

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
[Options]
variable: tag={{newUuid}}
variable: dept={{dept_versions}}
{
  "kind": "policy",
  "owning_department_id": "{{dept}}",
  "title": "Versions One {{tag}}",
  "summary": "First summary",
  "valid_until": "2100-01-01",
  "document_version_ids": ["00000000-0000-4000-8000-0000000a0001"]
}
HTTP 201
[Captures]
item_id: jsonpath "$.id"
first_version_id: jsonpath "$.version.id"

# Version 2 replaces everything; a date moves from valid_until to review_by.
POST {{base_url}}/api/v1/library/items/{{item_id}}/versions
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{key_two}}
[Options]
variable: key_two={{newUuid}}
{
  "expected_version_no": 1,
  "title": "Versions Two {{tag}}",
  "summary": "Second summary",
  "review_by": "2100-02-02",
  "document_version_ids": ["00000000-0000-4000-8000-0000000a0001", "00000000-0000-4000-8000-0000000a0002"]
}
HTTP 201
[Captures]
second_version_id: jsonpath "$.version.id"
[Asserts]
header "Idempotent-Replayed" not exists
jsonpath "$.id" == {{item_id}}
jsonpath "$.expires_on" == "2100-02-02"
jsonpath "$.retired" == false
jsonpath "$.version.id" != {{first_version_id}}
jsonpath "$.version.version_no" == 2
jsonpath "$.version.title" == "Versions Two {{tag}}"
jsonpath "$.version.summary" == "Second summary"
jsonpath "$.version.valid_until" == null
jsonpath "$.version.review_by" == "2100-02-02"
jsonpath "$.version.document_version_ids" count == 2
jsonpath "$.version.recorded_by_subject_id" == "{{plain_user}}"

# The same key and body replays the stored status with the version it made; another body under the key is refused.
POST {{base_url}}/api/v1/library/items/{{item_id}}/versions
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{key_two}}
{
  "expected_version_no": 1,
  "title": "Versions Two {{tag}}",
  "summary": "Second summary",
  "review_by": "2100-02-02",
  "document_version_ids": ["00000000-0000-4000-8000-0000000a0001", "00000000-0000-4000-8000-0000000a0002"]
}
HTTP 201
[Asserts]
header "Idempotent-Replayed" == "true"
jsonpath "$.version.id" == {{second_version_id}}
jsonpath "$.version.version_no" == 2

POST {{base_url}}/api/v1/library/items/{{item_id}}/versions
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{key_two}}
{"expected_version_no": 1, "title": "Versions Other {{tag}}", "review_by": "2100-02-02"}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "IDEMPOTENCY_KEY_REUSED"

# A number that is no longer current answers 409 naming the current one, and writes nothing.
POST {{base_url}}/api/v1/library/items/{{item_id}}/versions
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"expected_version_no": 1, "title": "Versions Stale {{tag}}", "review_by": "2100-03-03"}
HTTP 409
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "OPTIMISTIC_LOCK_CONFLICT"
jsonpath "$.current_version_no" == 2

POST {{base_url}}/api/v1/library/items/{{item_id}}/versions
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"expected_version_no": 3, "title": "Versions Ahead {{tag}}", "review_by": "2100-03-03"}
HTTP 409
[Asserts]
jsonpath "$.errorCode" == "OPTIMISTIC_LOCK_CONFLICT"
jsonpath "$.current_version_no" == 2

# Version 3 removes the summary and the documents.
POST {{base_url}}/api/v1/library/items/{{item_id}}/versions
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"expected_version_no": 2, "title": "Versions Three {{tag}}", "valid_until": "2100-04-04"}
HTTP 201
[Asserts]
jsonpath "$.expires_on" == "2100-04-04"
jsonpath "$.version.version_no" == 3
jsonpath "$.version.summary" == null
jsonpath "$.version.document_version_ids" count == 0

# The list runs newest first and carries each summary; two to a page, the cursor opens the second page, which ends it.
GET {{base_url}}/api/v1/library/items/{{item_id}}/versions
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 3
jsonpath "$.items[0].version_no" == 3
jsonpath "$.items[0].summary" == null
jsonpath "$.items[1].version_no" == 2
jsonpath "$.items[1].id" == {{second_version_id}}
jsonpath "$.items[1].summary" == "Second summary"
jsonpath "$.items[2].version_no" == 1
jsonpath "$.items[2].id" == {{first_version_id}}
jsonpath "$.items[2].summary" == "First summary"
jsonpath "$.items[2].item_id" == {{item_id}}
jsonpath "$.next_cursor" == null

GET {{base_url}}/api/v1/library/items/{{item_id}}/versions?limit=2
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Captures]
cursor: jsonpath "$.next_cursor"
[Asserts]
jsonpath "$.items" count == 2
jsonpath "$.items[1].version_no" == 2
jsonpath "$.next_cursor" isString

GET {{base_url}}/api/v1/library/items/{{item_id}}/versions?limit=2&cursor={{cursor}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 1
jsonpath "$.items[0].version_no" == 1
jsonpath "$.next_cursor" == null

# A cursor of another item, a cursor that is none, and a limit out of range are refused.
POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"kind": "cv", "owning_department_id": "{{dept}}", "title": "Versions Other Item {{tag}}", "valid_until": "2100-01-01"}
HTTP 201
[Captures]
other_id: jsonpath "$.id"

GET {{base_url}}/api/v1/library/items/{{other_id}}/versions?cursor={{cursor}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "INVALID_CURSOR"

GET {{base_url}}/api/v1/library/items/{{item_id}}/versions?cursor=%21%21%21
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "INVALID_CURSOR"

GET {{base_url}}/api/v1/library/items/{{item_id}}/versions?limit=0
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

GET {{base_url}}/api/v1/library/items/{{item_id}}/versions?limit=101
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 400

# An item that is unknown, or of another tenant, or an id that is no UUID.
GET {{base_url}}/api/v1/library/items/00000000-0000-4000-8000-0000000000ff/versions
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 404
[Asserts]
jsonpath "$.errorCode" == "LIBRARY_ITEM_NOT_FOUND"

GET {{base_url}}/api/v1/library/items/{{item_id}}/versions
x-tenant-id: {{other_tenant}}
x-user-id: {{plain_user}}
HTTP 404
[Asserts]
jsonpath "$.errorCode" == "LIBRARY_ITEM_NOT_FOUND"

GET {{base_url}}/api/v1/library/items/not-a-uuid/versions
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 400

POST {{base_url}}/api/v1/library/items/00000000-0000-4000-8000-0000000000ff/versions
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"expected_version_no": 1, "title": "Versions Unknown {{tag}}", "valid_until": "2100-01-01"}
HTTP 404
[Asserts]
jsonpath "$.errorCode" == "LIBRARY_ITEM_NOT_FOUND"

POST {{base_url}}/api/v1/library/items/{{item_id}}/versions
x-tenant-id: {{other_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
Idempotency-Key: {{newUuid}}
{"expected_version_no": 3, "title": "Versions Other Tenant {{tag}}", "valid_until": "2100-01-01"}
HTTP 404
[Asserts]
jsonpath "$.errorCode" == "LIBRARY_ITEM_NOT_FOUND"

# The rules of a create hold for a version: a date, a field, a document and the schema.
POST {{base_url}}/api/v1/library/items/{{item_id}}/versions
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"expected_version_no": 3, "title": "Versions NoDate {{tag}}"}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "LIBRARY_VALIDITY_REQUIRED"

POST {{base_url}}/api/v1/library/items/{{item_id}}/versions
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"expected_version_no": 3, "title": "Versions Answer {{tag}}", "answer_text": "text", "valid_until": "2100-01-01"}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "LIBRARY_FIELD_INVALID"

POST {{base_url}}/api/v1/library/items/{{item_id}}/versions
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"expected_version_no": 3, "title": "Versions Unknown Document {{tag}}", "valid_until": "2100-01-01", "document_version_ids": ["00000000-0000-4000-8000-0000000000ff"]}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "DOCUMENT_REFERENCE_INVALID"
jsonpath "$.document_version_ids[0]" == "00000000-0000-4000-8000-0000000000ff"

POST {{base_url}}/api/v1/library/items/{{item_id}}/versions
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"expected_version_no": 3, "title": "Versions Peer Down {{tag}}", "valid_until": "2100-01-01", "document_version_ids": ["00000000-0000-4000-8000-0000000d0001"]}
HTTP 503
[Asserts]
jsonpath "$.errorCode" == "DOCUMENT_CHECK_UNAVAILABLE"

POST {{base_url}}/api/v1/library/items/{{item_id}}/versions
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"expected_version_no": 3, "title": "Versions Scanning {{tag}}", "valid_until": "2100-01-01", "document_version_ids": ["00000000-0000-4000-8000-0000000e0001"]}
HTTP 409
[Asserts]
jsonpath "$.errorCode" == "DOCUMENT_SCAN_PENDING"

POST {{base_url}}/api/v1/library/items/{{item_id}}/versions
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"expected_version_no": 3, "title": "Versions Infected {{tag}}", "valid_until": "2100-01-01", "document_version_ids": ["00000000-0000-4000-8000-0000000e0002"]}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "DOCUMENT_REFERENCE_INVALID"

POST {{base_url}}/api/v1/library/items/{{item_id}}/versions
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"title": "Versions NoNumber {{tag}}", "valid_until": "2100-01-01"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
body contains "expected_version_no"

POST {{base_url}}/api/v1/library/items/{{item_id}}/versions
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
{"expected_version_no": 3, "title": "Versions NoKey {{tag}}", "valid_until": "2100-01-01"}
HTTP 400
[Asserts]
body contains "Idempotency-Key"

POST {{base_url}}/api/v1/library/items/{{item_id}}/versions
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"expected_version_no": 0, "title": "Versions ZeroNumber {{tag}}", "valid_until": "2100-01-01"}
HTTP 400
[Asserts]
body contains "expected_version_no"

POST {{base_url}}/api/v1/library/items/{{item_id}}/versions
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"expected_version_no": 3, "title": "", "valid_until": "2100-01-01"}
HTTP 400
[Asserts]
body contains "title"

# The item still stands at version 3.
GET {{base_url}}/api/v1/library/items/{{item_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.version.version_no" == 3
jsonpath "$.version.title" == "Versions Three {{tag}}"
