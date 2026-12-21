# GET /api/v1/library/items (LLD §4.4, §4.8): ordered by item id, filtered by kind, department, client, title prefix and
# expiry, retired items left out unless asked for, keyset-paged, and never carrying a summary or an answer. The department
# is this file's own, so every read is scoped to this file's records.

POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
[Options]
variable: tag={{newUuid}}
variable: dept={{dept_list}}
{"name": "Library List Client {{tag}}", "kind": "owner"}
HTTP 201
[Captures]
client_id: jsonpath "$.id"

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"kind": "policy", "owning_department_id": "{{dept}}", "title": "List {{tag}} Safety", "summary": "List summary {{tag}}", "valid_until": "2100-01-01"}
HTTP 201
[Captures]
first_id: jsonpath "$.id"

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"kind": "approved_answer", "owning_department_id": "{{dept}}", "title": "List {{tag}} Answer", "answer_text": "List answer {{tag}}", "review_by": "2000-01-01"}
HTTP 201
[Captures]
second_id: jsonpath "$.id"

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"kind": "standing_qualification", "owning_department_id": "{{dept}}", "client_id": "{{client_id}}", "title": "List {{tag}} Standing", "valid_until": "2100-06-01"}
HTTP 201
[Captures]
third_id: jsonpath "$.id"

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"kind": "cv", "owning_department_id": "{{dept}}", "title": "List {{tag}} Retired", "valid_until": "2100-01-01"}
HTTP 201
[Captures]
retired_id: jsonpath "$.id"

POST {{base_url}}/api/v1/library/items/{{retired_id}}/retire
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"expected_version_no": 1}
HTTP 201

# The list runs by item id, leaves the retired item out, and carries neither a summary nor an answer text.
GET {{base_url}}/api/v1/library/items?department_id={{dept}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 3
jsonpath "$.items[0].id" == {{first_id}}
jsonpath "$.items[1].id" == {{second_id}}
jsonpath "$.items[2].id" == {{third_id}}
jsonpath "$.items[0].version.title" == "List {{tag}} Safety"
jsonpath "$.items[0].version.version_no" == 1
jsonpath "$.items[0].version.summary" not exists
jsonpath "$.items[1].version.answer_text" not exists
jsonpath "$.items[2].client_id" == "{{client_id}}"
jsonpath "$.next_cursor" == null
body not contains "List summary {{tag}}"
body not contains "List answer {{tag}}"

# A member of no department lists the same items; a retired item appears when asked for.
GET {{base_url}}/api/v1/library/items?department_id={{dept}}&include_retired=true
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 4

GET {{base_url}}/api/v1/library/items?department_id={{dept}}&include_retired=false
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:approver
HTTP 200
[Asserts]
jsonpath "$.items" count == 3

# Kind, client, title prefix and expiry filters.
GET {{base_url}}/api/v1/library/items?department_id={{dept}}&kind=approved_answer
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 1
jsonpath "$.items[0].id" == {{second_id}}

GET {{base_url}}/api/v1/library/items?department_id={{dept}}&client_id={{client_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 1
jsonpath "$.items[0].id" == {{third_id}}

GET {{base_url}}/api/v1/library/items?department_id={{dept}}&title_prefix=List%20{{tag}}%20Stand
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 1
jsonpath "$.items[0].id" == {{third_id}}

GET {{base_url}}/api/v1/library/items?department_id={{dept}}&title_prefix=%25
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 0

GET {{base_url}}/api/v1/library/items?department_id={{dept}}&expiring_before=2050-01-01
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 1
jsonpath "$.items[0].id" == {{second_id}}
jsonpath "$.items[0].expired" == true

GET {{base_url}}/api/v1/library/items?department_id={{newUuid}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 0

GET {{base_url}}/api/v1/library/items?department_id={{dept}}
x-tenant-id: {{other_tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 0

# Paging: two to a page, the cursor from the first page opens the second, which ends the list.
GET {{base_url}}/api/v1/library/items?department_id={{dept}}&limit=2
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Captures]
cursor: jsonpath "$.next_cursor"
[Asserts]
jsonpath "$.items" count == 2
jsonpath "$.items[1].id" == {{second_id}}
jsonpath "$.next_cursor" isString

GET {{base_url}}/api/v1/library/items?department_id={{dept}}&limit=2&cursor={{cursor}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 1
jsonpath "$.items[0].id" == {{third_id}}
jsonpath "$.next_cursor" == null

# A kind that is none, ids that are none, a date that is none, a limit out of range, a flag that is no boolean and
# cursors that are none are refused.
GET {{base_url}}/api/v1/library/items?kind=brochure
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
body contains "kind"

GET {{base_url}}/api/v1/library/items?department_id=not-a-uuid
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 400
[Asserts]
body contains "department_id"

GET {{base_url}}/api/v1/library/items?client_id=not-a-uuid
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 400
[Asserts]
body contains "client_id"

GET {{base_url}}/api/v1/library/items?expiring_before=next-week
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 400
[Asserts]
body contains "expiring_before"

GET {{base_url}}/api/v1/library/items?limit=0
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 400

GET {{base_url}}/api/v1/library/items?limit=101
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 400

GET {{base_url}}/api/v1/library/items?include_retired=yes
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 400
[Asserts]
body contains "include_retired"

GET {{base_url}}/api/v1/library/items?cursor=%21%21%21
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "INVALID_CURSOR"
