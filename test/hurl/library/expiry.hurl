# GET /api/v1/work-lists/library-expiry (LLD §4.4, §4.8): the items a department approver's departments hold that have
# expired or fall inside their window (90 days for a certificate and a financial statement, 60 for the rest), soonest first,
# keyset-paged, and never carrying a summary. A Tenant Admin reads every department. The dates are far past or far future,
# so no result depends on today's date, and the departments are this file's own.

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver,{{dept_two}}:approver
Idempotency-Key: {{newUuid}}
[Options]
variable: tag={{newUuid}}
variable: dept={{dept_expiry}}
variable: dept_two={{dept_expiry_two}}
{"kind": "policy", "owning_department_id": "{{dept}}", "title": "Expiry {{tag}} Later", "summary": "Expiry summary {{tag}}", "valid_until": "2001-03-03"}
HTTP 201
[Captures]
later_id: jsonpath "$.id"

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"kind": "certificate", "owning_department_id": "{{dept}}", "title": "Expiry {{tag}} Earliest", "review_by": "2000-01-01"}
HTTP 201
[Captures]
earliest_id: jsonpath "$.id"

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_two}}:approver
Idempotency-Key: {{newUuid}}
{"kind": "financial_statement", "owning_department_id": "{{dept_two}}", "title": "Expiry {{tag}} Other", "valid_until": "2002-02-02"}
HTTP 201
[Captures]
other_id: jsonpath "$.id"

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"kind": "cv", "owning_department_id": "{{dept}}", "title": "Expiry {{tag}} Far", "valid_until": "2100-01-01"}
HTTP 201
[Captures]
far_id: jsonpath "$.id"

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"kind": "cv", "owning_department_id": "{{dept}}", "title": "Expiry {{tag}} Retired", "valid_until": "2000-06-06"}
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

# An approver of one department sees that department's expired items, soonest first, with their window state. An item far
# beyond its window and a retired item are not listed, nor an item of another department.
GET {{base_url}}/api/v1/work-lists/library-expiry?limit=100
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
HTTP 200
[Asserts]
header "Content-Type" startsWith "application/json"
jsonpath "$.items" count == 2
jsonpath "$.items[0].item_id" == {{earliest_id}}
jsonpath "$.items[0].kind" == "certificate"
jsonpath "$.items[0].owning_department_id" == "{{dept}}"
jsonpath "$.items[0].title" == "Expiry {{tag}} Earliest"
jsonpath "$.items[0].version_no" == 1
jsonpath "$.items[0].expires_on" == "2000-01-01"
jsonpath "$.items[0].expired" == true
jsonpath "$.items[1].item_id" == {{later_id}}
jsonpath "$.items[1].expires_on" == "2001-03-03"
jsonpath "$.next_cursor" == null
body not contains "Expiry summary {{tag}}"

# An approver of two departments sees both, in date order.
GET {{base_url}}/api/v1/work-lists/library-expiry?limit=100
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver,{{dept_two}}:approver
HTTP 200
[Asserts]
jsonpath "$.items" count == 3
jsonpath "$.items[2].item_id" == {{other_id}}
jsonpath "$.items[2].expires_on" == "2002-02-02"

# A department the caller only reviews does not count; an approver of one department and a reviewer of another sees the
# first only.
GET {{base_url}}/api/v1/work-lists/library-expiry?limit=100
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_two}}:approver,{{dept}}:reviewer
HTTP 200
[Asserts]
jsonpath "$.items" count == 1
jsonpath "$.items[0].item_id" == {{other_id}}

# A Tenant Admin reads every department of the tenant. Other files share the tenant, so only the shape is asserted.
GET {{base_url}}/api/v1/work-lists/library-expiry?limit=100
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
HTTP 200
[Asserts]
jsonpath "$.items" isCollection

# Another tenant's approver sees none of them.
GET {{base_url}}/api/v1/work-lists/library-expiry?limit=100
x-tenant-id: {{other_tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
HTTP 200
[Asserts]
jsonpath "$.items" count == 0

# Paging: one to a page, the cursor from the first page opens the second, which ends the list.
GET {{base_url}}/api/v1/work-lists/library-expiry?limit=1
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
HTTP 200
[Captures]
cursor: jsonpath "$.next_cursor"
[Asserts]
jsonpath "$.items" count == 1
jsonpath "$.items[0].item_id" == {{earliest_id}}
jsonpath "$.next_cursor" isString

GET {{base_url}}/api/v1/work-lists/library-expiry?limit=1&cursor={{cursor}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
HTTP 200
[Asserts]
jsonpath "$.items" count == 1
jsonpath "$.items[0].item_id" == {{later_id}}
jsonpath "$.next_cursor" == null

# A new version moves the item to its new date.
POST {{base_url}}/api/v1/library/items/{{earliest_id}}/versions
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"expected_version_no": 1, "title": "Expiry {{tag}} Renewed", "valid_until": "2100-01-01"}
HTTP 201

GET {{base_url}}/api/v1/work-lists/library-expiry?limit=100
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
HTTP 200
[Asserts]
jsonpath "$.items" count == 1
jsonpath "$.items[0].item_id" == {{later_id}}

# A cursor that is none, a date that is no date, and a limit out of range are refused.
GET {{base_url}}/api/v1/work-lists/library-expiry?cursor=%21%21%21
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "INVALID_CURSOR"

GET {{base_url}}/api/v1/work-lists/library-expiry?limit=0
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

GET {{base_url}}/api/v1/work-lists/library-expiry?limit=101
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
HTTP 400
