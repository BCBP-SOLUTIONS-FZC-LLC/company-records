# GET /api/v1/library/items/{item_id} (LLD §4.8): the item with its current version, whoever the reader is; an item that
# is unknown or of another tenant answers 404. Every title carries this run's tag and the department is this file's own.

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
[Options]
variable: tag={{newUuid}}
variable: dept={{dept_read}}
{
  "kind": "financial_statement",
  "owning_department_id": "{{dept}}",
  "title": "Read One {{tag}}",
  "summary": "Synthetic summary {{tag}}",
  "valid_until": "2000-01-01",
  "document_version_ids": ["00000000-0000-4000-8000-0000000a0001"]
}
HTTP 201
[Captures]
item_id: jsonpath "$.id"
version_id: jsonpath "$.version.id"

GET {{base_url}}/api/v1/library/items/{{item_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
header "Content-Type" startsWith "application/json"
jsonpath "$.id" == {{item_id}}
jsonpath "$.kind" == "financial_statement"
jsonpath "$.owning_department_id" == "{{dept}}"
jsonpath "$.client_id" == null
jsonpath "$.retired" == false
jsonpath "$.expires_on" == "2000-01-01"
jsonpath "$.expired" == true
jsonpath "$.version.id" == {{version_id}}
jsonpath "$.version.item_id" == {{item_id}}
jsonpath "$.version.version_no" == 1
jsonpath "$.version.title" == "Read One {{tag}}"
jsonpath "$.version.summary" == "Synthetic summary {{tag}}"
jsonpath "$.version.answer_text" == null
jsonpath "$.version.valid_until" == "2000-01-01"
jsonpath "$.version.review_by" == null
jsonpath "$.version.document_version_ids[0]" == "00000000-0000-4000-8000-0000000a0001"
jsonpath "$.version.retired" == false
jsonpath "$.version.recorded_by_subject_id" == "{{plain_user}}"
jsonpath "$.version.created_at" isString

# A member of another department, and an approver of it, read the same item.
GET {{base_url}}/api/v1/library/items/{{item_id}}
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-departments: {{dept_bd}}:preparator
HTTP 200
[Asserts]
jsonpath "$.version.summary" == "Synthetic summary {{tag}}"

# An item with a date that has not passed is not expired.
POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"kind": "cv", "owning_department_id": "{{dept}}", "title": "Read Far {{tag}}", "review_by": "2100-01-01"}
HTTP 201
[Captures]
far_id: jsonpath "$.id"

GET {{base_url}}/api/v1/library/items/{{far_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.expired" == false
jsonpath "$.version.summary" == null

# Another tenant, an id nobody holds, and an id that is no UUID.
GET {{base_url}}/api/v1/library/items/{{item_id}}
x-tenant-id: {{other_tenant}}
x-user-id: {{plain_user}}
HTTP 404
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "LIBRARY_ITEM_NOT_FOUND"

GET {{base_url}}/api/v1/library/items/00000000-0000-4000-8000-0000000000ff
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 404
[Asserts]
jsonpath "$.errorCode" == "LIBRARY_ITEM_NOT_FOUND"

GET {{base_url}}/api/v1/library/items/not-a-uuid
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
