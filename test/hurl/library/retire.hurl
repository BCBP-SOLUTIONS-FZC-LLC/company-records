# POST /api/v1/library/items/{item_id}/retire and /restore (LLD §4.8, §3.7): each writes a new version that copies the
# content forward with the retired flag changed, a retired item accepts only a restore, a number that is not current
# answers 409, and the same key replays. Every title carries this run's tag and the department is this file's own.

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
[Options]
variable: tag={{newUuid}}
variable: dept={{dept_retire}}
{
  "kind": "approved_answer",
  "owning_department_id": "{{dept}}",
  "title": "Retire One {{tag}}",
  "answer_text": "Synthetic answer {{tag}}",
  "valid_until": "2100-01-01",
  "document_version_ids": ["00000000-0000-4000-8000-0000000a0001"]
}
HTTP 201
[Captures]
item_id: jsonpath "$.id"

# A restore of an item that is not retired is refused.
POST {{base_url}}/api/v1/library/items/{{item_id}}/restore
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"expected_version_no": 1}
HTTP 409
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "LIBRARY_ITEM_NOT_RETIRED"

# A retire copies the content forward as version 2.
POST {{base_url}}/api/v1/library/items/{{item_id}}/retire
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{key_retire}}
[Options]
variable: key_retire={{newUuid}}
{"expected_version_no": 1}
HTTP 201
[Captures]
retired_version_id: jsonpath "$.version.id"
[Asserts]
header "Idempotent-Replayed" not exists
jsonpath "$.id" == {{item_id}}
jsonpath "$.retired" == true
jsonpath "$.expires_on" == "2100-01-01"
jsonpath "$.version.version_no" == 2
jsonpath "$.version.retired" == true
jsonpath "$.version.title" == "Retire One {{tag}}"
jsonpath "$.version.answer_text" == "Synthetic answer {{tag}}"
jsonpath "$.version.valid_until" == "2100-01-01"
jsonpath "$.version.document_version_ids" count == 1
jsonpath "$.version.recorded_by_subject_id" == "{{plain_user}}"

POST {{base_url}}/api/v1/library/items/{{item_id}}/retire
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{key_retire}}
{"expected_version_no": 1}
HTTP 201
[Asserts]
header "Idempotent-Replayed" == "true"
jsonpath "$.version.id" == {{retired_version_id}}
jsonpath "$.retired" == true

# The retired item stays readable, leaves the list unless asked for, and accepts no retire and no new version of content
# that keeps it retired.
GET {{base_url}}/api/v1/library/items/{{item_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.retired" == true
jsonpath "$.version.answer_text" == "Synthetic answer {{tag}}"

GET {{base_url}}/api/v1/library/items?department_id={{dept}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 0

GET {{base_url}}/api/v1/library/items?department_id={{dept}}&include_retired=true
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 1
jsonpath "$.items[0].retired" == true

POST {{base_url}}/api/v1/library/items/{{item_id}}/retire
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"expected_version_no": 2}
HTTP 409
[Asserts]
jsonpath "$.errorCode" == "LIBRARY_ITEM_RETIRED"

POST {{base_url}}/api/v1/library/items/{{item_id}}/versions
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"expected_version_no": 2, "title": "Retire Edit {{tag}}", "valid_until": "2100-01-01"}
HTTP 409
[Asserts]
jsonpath "$.errorCode" == "LIBRARY_ITEM_RETIRED"

# A restore with a number that is no longer current answers 409 naming the current one; only an approver restores.
POST {{base_url}}/api/v1/library/items/{{item_id}}/restore
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"expected_version_no": 1}
HTTP 409
[Asserts]
jsonpath "$.errorCode" == "OPTIMISTIC_LOCK_CONFLICT"
jsonpath "$.current_version_no" == 2

POST {{base_url}}/api/v1/library/items/{{item_id}}/restore
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:preparator
Idempotency-Key: {{newUuid}}
{"expected_version_no": 2}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

# The restore copies the content forward as version 3 with the flag cleared.
POST {{base_url}}/api/v1/library/items/{{item_id}}/restore
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{key_restore}}
[Options]
variable: key_restore={{newUuid}}
{"expected_version_no": 2}
HTTP 201
[Captures]
restored_version_id: jsonpath "$.version.id"
[Asserts]
header "Idempotent-Replayed" not exists
jsonpath "$.retired" == false
jsonpath "$.version.version_no" == 3
jsonpath "$.version.retired" == false
jsonpath "$.version.title" == "Retire One {{tag}}"
jsonpath "$.version.answer_text" == "Synthetic answer {{tag}}"

POST {{base_url}}/api/v1/library/items/{{item_id}}/restore
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{key_restore}}
{"expected_version_no": 2}
HTTP 201
[Asserts]
header "Idempotent-Replayed" == "true"
jsonpath "$.version.id" == {{restored_version_id}}
jsonpath "$.retired" == false

GET {{base_url}}/api/v1/library/items?department_id={{dept}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 1
jsonpath "$.items[0].retired" == false

GET {{base_url}}/api/v1/library/items/{{item_id}}/versions
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 3
jsonpath "$.items[0].retired" == false
jsonpath "$.items[1].retired" == true
jsonpath "$.items[2].retired" == false
jsonpath "$.items[0].answer_text" == "Synthetic answer {{tag}}"
jsonpath "$.items[1].answer_text" == "Synthetic answer {{tag}}"

# The item takes a new version again after the restore.
POST {{base_url}}/api/v1/library/items/{{item_id}}/versions
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"expected_version_no": 3, "title": "Retire After {{tag}}", "answer_text": "Later answer", "valid_until": "2100-01-01"}
HTTP 201
[Asserts]
jsonpath "$.version.version_no" == 4

# An item that is unknown, an item of another tenant, a body that breaks the schema and a missing key.
POST {{base_url}}/api/v1/library/items/00000000-0000-4000-8000-0000000000ff/retire
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"expected_version_no": 1}
HTTP 404
[Asserts]
jsonpath "$.errorCode" == "LIBRARY_ITEM_NOT_FOUND"

POST {{base_url}}/api/v1/library/items/{{item_id}}/retire
x-tenant-id: {{other_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
Idempotency-Key: {{newUuid}}
{"expected_version_no": 4}
HTTP 404
[Asserts]
jsonpath "$.errorCode" == "LIBRARY_ITEM_NOT_FOUND"

POST {{base_url}}/api/v1/library/items/00000000-0000-4000-8000-0000000000ff/restore
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"expected_version_no": 1}
HTTP 404
[Asserts]
jsonpath "$.errorCode" == "LIBRARY_ITEM_NOT_FOUND"

POST {{base_url}}/api/v1/library/items/{{item_id}}/retire
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
body contains "expected_version_no"

POST {{base_url}}/api/v1/library/items/{{item_id}}/restore
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"expected_version_no": 0}
HTTP 400
[Asserts]
body contains "expected_version_no"

POST {{base_url}}/api/v1/library/items/{{item_id}}/retire
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
{"expected_version_no": 4}
HTTP 400
[Asserts]
body contains "Idempotency-Key"

POST {{base_url}}/api/v1/library/items/{{item_id}}/restore
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
Content-Type: application/json
```
{not json
```
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
