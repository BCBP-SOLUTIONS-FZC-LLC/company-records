# Who may call the six vendor routes (LLD §4.1, §4.7): only a Procurement user writes, at any level, and a Tenant Admin
# does not. Everyone reads. A request with no identity is refused before any record is read.

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
[Options]
variable: tag={{newUuid}}
{"name": "Access {{tag}}"}
HTTP 201
[Captures]
vendor_id: jsonpath "$.id"

# No identity header, or one that is not a UUID, answers 401 on every route.
GET {{base_url}}/api/v1/vendors
HTTP 401
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "IDENTITY_MISSING"

POST {{base_url}}/api/v1/vendors
Idempotency-Key: {{newUuid}}
{"name": "Access NoIdentity {{tag}}"}
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "IDENTITY_MISSING"

GET {{base_url}}/api/v1/vendors/{{vendor_id}}
x-user-id: {{plain_user}}
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "IDENTITY_MISSING"

PATCH {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{tenant}}
x-departments: {{dept_procurement}}:approver
{"record_version": 1, "name": "Access NoUser {{tag}}"}
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "IDENTITY_MISSING"

POST {{base_url}}/api/v1/vendors/{{vendor_id}}/archive
x-tenant-id: not-a-uuid
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 1}
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "IDENTITY_MISSING"

POST {{base_url}}/api/v1/vendors/{{vendor_id}}/restore
x-tenant-id: {{tenant}}
x-user-id: not-a-uuid
x-departments: {{dept_procurement}}:approver
{"record_version": 1}
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "IDENTITY_MISSING"

# A Tenant Admin, a Tender Admin, a Tender/BD user, a Contracts user and a member of no department write nothing.
POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-tenant-roles: tenant_admin
Idempotency-Key: {{newUuid}}
{"name": "Access TenantAdmin {{tag}}"}
HTTP 403
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
{"name": "Access TenderAdmin {{tag}}"}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:approver
Idempotency-Key: {{newUuid}}
{"name": "Access BD {{tag}}"}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_contracts}}:approver
Idempotency-Key: {{newUuid}}
{"name": "Access Contracts {{tag}}"}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
Idempotency-Key: {{newUuid}}
{"name": "Access Member {{tag}}"}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

PATCH {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-tenant-roles: tenant_admin
{"record_version": 1, "name": "Access Edited {{tag}}"}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

PATCH {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:approver
{"record_version": 1, "name": "Access Edited {{tag}}"}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

POST {{base_url}}/api/v1/vendors/{{vendor_id}}/archive
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-tenant-roles: tenant_admin
{"record_version": 1}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

POST {{base_url}}/api/v1/vendors/{{vendor_id}}/restore
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
{"record_version": 1}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

# Each of them reads the list.
GET {{base_url}}/api/v1/vendors?name_prefix=Access%20{{tag}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-tenant-roles: tenant_admin
HTTP 200
[Asserts]
jsonpath "$.items" count == 1

GET {{base_url}}/api/v1/vendors?name_prefix=Access%20{{tag}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_contracts}}:approver
HTTP 200
[Asserts]
jsonpath "$.items" count == 1

# None of those changed the vendor.
GET {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.name" == "Access {{tag}}"
jsonpath "$.record_version" == 1
jsonpath "$.archived_at" == null
