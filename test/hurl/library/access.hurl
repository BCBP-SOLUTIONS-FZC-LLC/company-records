# Who may call the eight library routes (LLD §4.1, §4.8): an approver of the owning department and a Tenant Admin write, a
# member of any department or of none reads, and only an approver or a Tenant Admin reads the expiry work list. A request
# with no identity is refused before any record is read. Every item belongs to this run's own department.

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
[Options]
variable: tag={{newUuid}}
variable: dept={{dept_access}}
{"kind": "policy", "owning_department_id": "{{dept}}", "title": "Access {{tag}}", "summary": "Synthetic summary", "valid_until": "2100-01-01"}
HTTP 201
[Captures]
item_id: jsonpath "$.id"

# No identity header, or one that is not a UUID, answers 401 on every route.
GET {{base_url}}/api/v1/library/items
HTTP 401
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "IDENTITY_MISSING"

POST {{base_url}}/api/v1/library/items
Idempotency-Key: {{newUuid}}
{"kind": "policy", "owning_department_id": "{{dept}}", "title": "Access NoIdentity {{tag}}", "valid_until": "2100-01-01"}
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "IDENTITY_MISSING"

GET {{base_url}}/api/v1/library/items/{{item_id}}
x-user-id: {{plain_user}}
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "IDENTITY_MISSING"

GET {{base_url}}/api/v1/library/items/{{item_id}}/versions
x-tenant-id: not-a-uuid
x-user-id: {{plain_user}}
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "IDENTITY_MISSING"

POST {{base_url}}/api/v1/library/items/{{item_id}}/versions
x-tenant-id: {{tenant}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"expected_version_no": 1, "title": "Access NoUser {{tag}}", "valid_until": "2100-01-01"}
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "IDENTITY_MISSING"

POST {{base_url}}/api/v1/library/items/{{item_id}}/retire
x-tenant-id: {{tenant}}
x-user-id: not-a-uuid
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"expected_version_no": 1}
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "IDENTITY_MISSING"

POST {{base_url}}/api/v1/library/items/{{item_id}}/restore
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
Idempotency-Key: {{newUuid}}
{"expected_version_no": 1}
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "IDENTITY_MISSING"

GET {{base_url}}/api/v1/work-lists/library-expiry
x-tenant-id: {{tenant}}
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "IDENTITY_MISSING"

# A preparator, a reviewer, an approver of another department, a Tender Admin and a member of no department create
# nothing and change nothing.
POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:preparator
Idempotency-Key: {{newUuid}}
{"kind": "policy", "owning_department_id": "{{dept}}", "title": "Access Preparator {{tag}}", "valid_until": "2100-01-01"}
HTTP 403
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:reviewer
Idempotency-Key: {{newUuid}}
{"kind": "policy", "owning_department_id": "{{dept}}", "title": "Access Reviewer {{tag}}", "valid_until": "2100-01-01"}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:approver
Idempotency-Key: {{newUuid}}
{"kind": "policy", "owning_department_id": "{{dept}}", "title": "Access Other {{tag}}", "valid_until": "2100-01-01"}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
{"kind": "policy", "owning_department_id": "{{dept}}", "title": "Access TenderAdmin {{tag}}", "valid_until": "2100-01-01"}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
Idempotency-Key: {{newUuid}}
{"kind": "policy", "owning_department_id": "{{dept}}", "title": "Access Nobody {{tag}}", "valid_until": "2100-01-01"}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

POST {{base_url}}/api/v1/library/items/{{item_id}}/versions
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:reviewer
Idempotency-Key: {{newUuid}}
{"expected_version_no": 1, "title": "Access Reviewer {{tag}}", "valid_until": "2100-01-01"}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

POST {{base_url}}/api/v1/library/items/{{item_id}}/retire
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:approver
Idempotency-Key: {{newUuid}}
{"expected_version_no": 1}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

POST {{base_url}}/api/v1/library/items/{{item_id}}/restore
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
{"expected_version_no": 1}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

# A Tenant Admin maintains an item of any department.
POST {{base_url}}/api/v1/library/items
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
Idempotency-Key: {{newUuid}}
{"kind": "certificate", "owning_department_id": "{{dept}}", "title": "Access TenantAdmin {{tag}}", "valid_until": "2100-01-01"}
HTTP 201
[Asserts]
jsonpath "$.owning_department_id" == "{{dept}}"

POST {{base_url}}/api/v1/library/items/{{item_id}}/versions
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
Idempotency-Key: {{newUuid}}
{"expected_version_no": 1, "title": "Access Second {{tag}}", "valid_until": "2100-01-01"}
HTTP 201
[Asserts]
jsonpath "$.version.version_no" == 2

# A member of any department, and a member of none, reads the item, its versions and the list.
GET {{base_url}}/api/v1/library/items/{{item_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.id" == {{item_id}}
jsonpath "$.version.version_no" == 2

GET {{base_url}}/api/v1/library/items/{{item_id}}/versions
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_contracts}}:preparator
HTTP 200
[Asserts]
jsonpath "$.items" count == 2

GET {{base_url}}/api/v1/library/items?department_id={{dept}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 2

# The expiry work list is for an approver and a Tenant Admin. A reviewer, a Tender Admin and a member of none are refused.
GET {{base_url}}/api/v1/work-lists/library-expiry
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:reviewer
HTTP 403
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

GET {{base_url}}/api/v1/work-lists/library-expiry
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-tenant-roles: tender_admin
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

GET {{base_url}}/api/v1/work-lists/library-expiry
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

GET {{base_url}}/api/v1/work-lists/library-expiry
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept}}:approver
HTTP 200

GET {{base_url}}/api/v1/work-lists/library-expiry
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
HTTP 200
