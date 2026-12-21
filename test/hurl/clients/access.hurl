# Who may call the six client routes (LLD §4.1, §4.6) and the refusals before any record is read: no identity, a role or
# department that may read but not write, and a body that is not JSON. A Tender/BD user or a Tender Admin writes; a
# Tenant Admin, a Procurement user, a Contracts user and a member of no department only read.

POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
[Options]
variable: tag={{newUuid}}
{"name": "Access {{tag}}", "kind": "owner"}
HTTP 201
[Captures]
client_id: jsonpath "$.id"

# No identity header, or one that is not a UUID, answers 401 on every route.
GET {{base_url}}/api/v1/clients
HTTP 401
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "IDENTITY_MISSING"

POST {{base_url}}/api/v1/clients
Idempotency-Key: {{newUuid}}
{"name": "Access NoIdentity {{tag}}", "kind": "owner"}
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "IDENTITY_MISSING"

GET {{base_url}}/api/v1/clients/{{client_id}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "IDENTITY_MISSING"

PATCH {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{tenant}}
x-tenant-roles: tender_admin
{"record_version": 1, "name": "Access NoUser {{tag}}"}
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "IDENTITY_MISSING"

POST {{base_url}}/api/v1/clients/{{client_id}}/archive
x-tenant-id: not-a-uuid
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"record_version": 1}
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "IDENTITY_MISSING"

POST {{base_url}}/api/v1/clients/{{client_id}}/restore
x-tenant-id: {{tenant}}
x-user-id: not-a-uuid
x-tenant-roles: tender_admin
{"record_version": 1}
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "IDENTITY_MISSING"

# A Tenant Admin, a Procurement user, a Contracts user and a member of no department read but write nothing.
POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-tenant-roles: tenant_admin
Idempotency-Key: {{newUuid}}
{"name": "Access TenantAdmin {{tag}}", "kind": "owner"}
HTTP 403
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
{"name": "Access Procurement {{tag}}", "kind": "owner"}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_contracts}}:approver
Idempotency-Key: {{newUuid}}
{"name": "Access Contracts {{tag}}", "kind": "owner"}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
Idempotency-Key: {{newUuid}}
{"name": "Access Member {{tag}}", "kind": "owner"}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

PATCH {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-tenant-roles: tenant_admin
{"record_version": 1, "name": "Access Edited {{tag}}"}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

PATCH {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 1, "name": "Access Edited {{tag}}"}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

POST {{base_url}}/api/v1/clients/{{client_id}}/archive
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_contracts}}:approver
{"record_version": 1}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

POST {{base_url}}/api/v1/clients/{{client_id}}/restore
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
{"record_version": 1}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

# None of those changed the client.
GET {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 200
[Asserts]
jsonpath "$.name" == "Access {{tag}}"
jsonpath "$.record_version" == 1
jsonpath "$.archived_at" == null

GET {{base_url}}/api/v1/clients?name_prefix=Access%20
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 200
[Asserts]
jsonpath "$.items" count == 1

# A body that is not application/json answers 415 on each route that takes one.
POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
Content-Type: text/plain
```
{"name": "Access Text {{tag}}", "kind": "owner"}
```
HTTP 415
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "UNSUPPORTED_MEDIA_TYPE"

PATCH {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Content-Type: application/x-www-form-urlencoded
`record_version=1&name=x`
HTTP 415
[Asserts]
jsonpath "$.errorCode" == "UNSUPPORTED_MEDIA_TYPE"

POST {{base_url}}/api/v1/clients/{{client_id}}/archive
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Content-Type: text/plain
`record_version=1`
HTTP 415
[Asserts]
jsonpath "$.errorCode" == "UNSUPPORTED_MEDIA_TYPE"

POST {{base_url}}/api/v1/clients/{{client_id}}/restore
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Content-Type: text/plain
`record_version=1`
HTTP 415
[Asserts]
jsonpath "$.errorCode" == "UNSUPPORTED_MEDIA_TYPE"
