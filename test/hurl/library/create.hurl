# POST /api/v1/library/items (LLD §4.8, §4.3): the main path for an approver, the idempotency key, a standing
# qualification and its client, the documents an item names, and the schema and rule refusals. Document versions of the
# Tender Service stub are library documents unless their id starts 0000000b (a vendor prequalification document),
# 0000000c0001 is in quarantine, 0000000e0001 is still being scanned, 0000000e0002 is infected, 0000000d0001 makes the Tender Service answer 503, 00000000-0000-4000-8000-0000000000de is
# deleted and 00000000-0000-4000-8000-0000000000ff is unknown. Every title carries this run's tag, and the department is
# this file's own.

POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
[Options]
variable: tag={{newUuid}}
variable: dept={{dept_create}}
{"name": "Library Create Client {{tag}}", "kind": "owner"}
HTTP 201
[Captures]
client_id: jsonpath "$.id"

POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
{"name": "Library Create Archived Client {{tag}}", "kind": "owner"}
HTTP 201
[Captures]
archived_client_id: jsonpath "$.id"

POST {{base_url}}/api/v1/clients/{{archived_client_id}}/archive
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"record_version": 1}
HTTP 200

# An approver creates a policy with everything the schema allows.
POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{key_one}}
[Options]
variable: key_one={{newUuid}}
{
  "kind": "policy",
  "owning_department_id": "{{dept}}",
  "title": "  Create One {{tag}} ",
  "summary": "Synthetic summary {{tag}}",
  "valid_until": "2100-06-30",
  "document_version_ids": ["00000000-0000-4000-8000-0000000a0001", "00000000-0000-4000-8000-0000000a0001"]
}
HTTP 201
[Captures]
item_id: jsonpath "$.id"
version_id: jsonpath "$.version.id"
[Asserts]
header "Idempotent-Replayed" not exists
header "Content-Type" startsWith "application/json"
jsonpath "$.id" isString
jsonpath "$.kind" == "policy"
jsonpath "$.owning_department_id" == "{{dept}}"
jsonpath "$.client_id" == null
jsonpath "$.source_content_version_id" == null
jsonpath "$.source_tender_id" == null
jsonpath "$.retired" == false
jsonpath "$.expires_on" == "2100-06-30"
jsonpath "$.expired" == false
jsonpath "$.version.item_id" == {{item_id}}
jsonpath "$.version.version_no" == 1
jsonpath "$.version.title" == "Create One {{tag}}"
jsonpath "$.version.summary" == "Synthetic summary {{tag}}"
jsonpath "$.version.answer_text" == null
jsonpath "$.version.valid_until" == "2100-06-30"
jsonpath "$.version.review_by" == null
jsonpath "$.version.document_version_ids" count == 1
jsonpath "$.version.retired" == false
jsonpath "$.version.recorded_by_subject_id" == "{{plain_user}}"

# The same key and body replays the stored status with the item as it stands, marked as a replay.
POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{key_one}}
{
  "kind": "policy",
  "owning_department_id": "{{dept}}",
  "title": "  Create One {{tag}} ",
  "summary": "Synthetic summary {{tag}}",
  "valid_until": "2100-06-30",
  "document_version_ids": ["00000000-0000-4000-8000-0000000a0001", "00000000-0000-4000-8000-0000000a0001"]
}
HTTP 201
[Asserts]
header "Idempotent-Replayed" == "true"
jsonpath "$.id" == {{item_id}}
jsonpath "$.version.id" == {{version_id}}
jsonpath "$.version.summary" == "Synthetic summary {{tag}}"

# The same key with another body is refused, and the list holds the one item.
POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{key_one}}
{"kind": "policy", "owning_department_id": "{{dept}}", "title": "Create Other {{tag}}", "valid_until": "2100-06-30"}
HTTP 422
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "IDEMPOTENCY_KEY_REUSED"

GET {{base_url}}/api/v1/library/items?department_id={{dept}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 1

# An approver of a department the Catalog does not know is refused, and nothing is written.
POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{unknown_dept}}:approver
Idempotency-Key: {{newUuid}}
[Options]
variable: unknown_dept={{newUuid}}
{"kind": "policy", "owning_department_id": "{{unknown_dept}}", "title": "Create Unknown Department {{tag}}", "valid_until": "2100-06-30"}
HTTP 422
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "DEPARTMENT_REFERENCE_INVALID"

GET {{base_url}}/api/v1/library/items?department_id={{unknown_dept}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 0

# A certificate with a review date, an item with the title only and a date, and a standing qualification.
POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"kind": "certificate", "owning_department_id": "{{dept}}", "title": "Create Review {{tag}}", "review_by": "2100-01-01"}
HTTP 201
[Asserts]
jsonpath "$.expires_on" == "2100-01-01"
jsonpath "$.version.valid_until" == null
jsonpath "$.version.review_by" == "2100-01-01"
jsonpath "$.version.summary" == null
jsonpath "$.version.document_version_ids" count == 0

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{
  "kind": "standing_qualification",
  "owning_department_id": "{{dept}}",
  "client_id": "{{client_id}}",
  "title": "Create Standing {{tag}}",
  "valid_until": "2100-01-01"
}
HTTP 201
[Asserts]
jsonpath "$.kind" == "standing_qualification"
jsonpath "$.client_id" == "{{client_id}}"

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{
  "kind": "approved_answer",
  "owning_department_id": "{{dept}}",
  "title": "Create Answer {{tag}}",
  "answer_text": "Synthetic answer {{tag}}",
  "review_by": "2100-01-01"
}
HTTP 201
[Asserts]
jsonpath "$.version.answer_text" == "Synthetic answer {{tag}}"

# Neither date, both dates, a client on an item that does not stand for one, a standing qualification without a client
# and an answer on another kind break a rule of the library.
POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"kind": "policy", "owning_department_id": "{{dept}}", "title": "Create NoDate {{tag}}"}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "LIBRARY_VALIDITY_REQUIRED"

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"kind": "policy", "owning_department_id": "{{dept}}", "title": "Create BothDates {{tag}}", "valid_until": "2100-01-01", "review_by": "2100-01-01"}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "LIBRARY_VALIDITY_REQUIRED"

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"kind": "policy", "owning_department_id": "{{dept}}", "client_id": "{{client_id}}", "title": "Create ClientOnPolicy {{tag}}", "valid_until": "2100-01-01"}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "LIBRARY_FIELD_INVALID"

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"kind": "standing_qualification", "owning_department_id": "{{dept}}", "title": "Create NoClient {{tag}}", "valid_until": "2100-01-01"}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "LIBRARY_FIELD_INVALID"

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"kind": "policy", "owning_department_id": "{{dept}}", "title": "Create AnswerOnPolicy {{tag}}", "answer_text": "text", "valid_until": "2100-01-01"}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "LIBRARY_FIELD_INVALID"

# A standing qualification names a client that exists and is not archived.
POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"kind": "standing_qualification", "owning_department_id": "{{dept}}", "client_id": "{{archived_client_id}}", "title": "Create Archived {{tag}}", "valid_until": "2100-01-01"}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "CLIENT_ARCHIVED"

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"kind": "standing_qualification", "owning_department_id": "{{dept}}", "client_id": "00000000-0000-4000-8000-0000000000ff", "title": "Create Unknown Client {{tag}}", "valid_until": "2100-01-01"}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "CLIENT_REFERENCE_INVALID"

# A document that is unknown, deleted, of another purpose or in quarantine is refused naming its id, and a Tender Service
# that is down answers 503. Nothing is written.
POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"kind": "policy", "owning_department_id": "{{dept}}", "title": "Create Unknown Document {{tag}}", "valid_until": "2100-01-01", "document_version_ids": ["00000000-0000-4000-8000-0000000000ff"]}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "DOCUMENT_REFERENCE_INVALID"
jsonpath "$.document_version_ids[0]" == "00000000-0000-4000-8000-0000000000ff"

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"kind": "policy", "owning_department_id": "{{dept}}", "title": "Create Deleted Document {{tag}}", "valid_until": "2100-01-01", "document_version_ids": ["00000000-0000-4000-8000-0000000000de"]}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "DOCUMENT_REFERENCE_INVALID"

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"kind": "policy", "owning_department_id": "{{dept}}", "title": "Create Other Purpose {{tag}}", "valid_until": "2100-01-01", "document_version_ids": ["00000000-0000-4000-8000-0000000b0001"]}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "DOCUMENT_REFERENCE_INVALID"

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"kind": "policy", "owning_department_id": "{{dept}}", "title": "Create Peer Down {{tag}}", "valid_until": "2100-01-01", "document_version_ids": ["00000000-0000-4000-8000-0000000d0001"]}
HTTP 503
[Asserts]
jsonpath "$.errorCode" == "DOCUMENT_CHECK_UNAVAILABLE"

# A file is named once its malware scan is clean: a running scan answers 409, and a blocked file 422, which wins.
POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"kind": "policy", "owning_department_id": "{{dept}}", "title": "Create Scanning {{tag}}", "valid_until": "2100-01-01", "document_version_ids": ["00000000-0000-4000-8000-0000000e0001"]}
HTTP 409
[Asserts]
jsonpath "$.errorCode" == "DOCUMENT_SCAN_PENDING"
jsonpath "$.document_version_ids[0]" == "00000000-0000-4000-8000-0000000e0001"

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"kind": "policy", "owning_department_id": "{{dept}}", "title": "Create Infected {{tag}}", "valid_until": "2100-01-01", "document_version_ids": ["00000000-0000-4000-8000-0000000e0001", "00000000-0000-4000-8000-0000000e0002"]}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "DOCUMENT_REFERENCE_INVALID"
jsonpath "$.document_version_ids" count == 1
jsonpath "$.document_version_ids[0]" == "00000000-0000-4000-8000-0000000e0002"

GET {{base_url}}/api/v1/library/items?department_id={{dept}}&title_prefix=Create%20Unknown
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 0

# A missing key, and a key of 7 characters, answer 400 naming the header.
POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
{"kind": "policy", "owning_department_id": "{{dept}}", "title": "Create NoKey {{tag}}", "valid_until": "2100-01-01"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
body contains "Idempotency-Key"

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: 1234567
{"kind": "policy", "owning_department_id": "{{dept}}", "title": "Create ShortKey {{tag}}", "valid_until": "2100-01-01"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

# A body that breaks the schema answers 400 and names the field.
POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"owning_department_id": "{{dept}}", "valid_until": "2100-01-01"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
body contains "kind"
body contains "title"

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"kind": "brochure", "owning_department_id": "{{dept}}", "title": "Create BadKind {{tag}}", "valid_until": "2100-01-01"}
HTTP 400
[Asserts]
body contains "kind"

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"kind": "policy", "title": "Create NoDepartment {{tag}}", "valid_until": "2100-01-01"}
HTTP 400
[Asserts]
body contains "owning_department_id"

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"kind": "policy", "owning_department_id": "{{dept}}", "title": "Create BadDate {{tag}}", "valid_until": "30/06/2100"}
HTTP 400
[Asserts]
body contains "valid_until"

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"kind": "policy", "owning_department_id": "{{dept}}", "title": "   ", "valid_until": "2100-01-01"}
HTTP 400
[Asserts]
body contains "title"

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"kind": "policy", "owning_department_id": "{{dept}}", "title": "Create BadDocuments {{tag}}", "valid_until": "2100-01-01", "document_version_ids": ["not-a-uuid"]}
HTTP 400

POST {{base_url}}/api/v1/library/items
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
