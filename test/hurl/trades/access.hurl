# Who may call the five trade routes (LLD §4.1, §4.7): a Procurement approver or a Tenant Admin writes, every member
# reads, and a request with no identity is refused before any record is read. The role decides before the Catalog is
# asked. The file runs in a tenant of its own.

POST {{base_url}}/api/v1/trades
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
Idempotency-Key: {{newUuid}}
[Options]
variable: own={{newUuid}}
{"name": "Access Civil"}
HTTP 201
[Captures]
trade_id: jsonpath "$.id"

# No identity header, or one that is not a UUID, answers 401 on every route.
GET {{base_url}}/api/v1/trades
HTTP 401
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "IDENTITY_MISSING"

POST {{base_url}}/api/v1/trades
Idempotency-Key: {{newUuid}}
{"name": "No identity"}
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "IDENTITY_MISSING"

PATCH {{base_url}}/api/v1/trades/{{trade_id}}
x-tenant-id: {{own}}
x-tenant-roles: tenant_admin
{"record_version": 1, "name": "No user"}
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "IDENTITY_MISSING"

POST {{base_url}}/api/v1/trades/{{trade_id}}/retire
x-tenant-id: not-a-uuid
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
{"record_version": 1}
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "IDENTITY_MISSING"

POST {{base_url}}/api/v1/trades/{{trade_id}}/restore
x-tenant-id: {{own}}
x-user-id: not-a-uuid
x-tenant-roles: tenant_admin
{"record_version": 1}
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "IDENTITY_MISSING"

# A Procurement user below approver, a Tender Admin, a Tender/BD approver and a member of no department read but write
# nothing.
POST {{base_url}}/api/v1/trades
x-tenant-id: {{own}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:preparator
Idempotency-Key: {{newUuid}}
{"name": "Access Preparator"}
HTTP 403
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

POST {{base_url}}/api/v1/trades
x-tenant-id: {{own}}
x-user-id: {{plain_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
{"name": "Access TenderAdmin"}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

POST {{base_url}}/api/v1/trades
x-tenant-id: {{own}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:approver
Idempotency-Key: {{newUuid}}
{"name": "Access BD"}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

POST {{base_url}}/api/v1/trades
x-tenant-id: {{own}}
x-user-id: {{plain_user}}
Idempotency-Key: {{newUuid}}
{"name": "Access Member"}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

PATCH {{base_url}}/api/v1/trades/{{trade_id}}
x-tenant-id: {{own}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:reviewer
{"record_version": 1, "name": "Access Edited"}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

POST {{base_url}}/api/v1/trades/{{trade_id}}/retire
x-tenant-id: {{own}}
x-user-id: {{plain_user}}
x-departments: {{dept_contracts}}:approver
{"record_version": 1}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

POST {{base_url}}/api/v1/trades/{{trade_id}}/restore
x-tenant-id: {{own}}
x-user-id: {{plain_user}}
{"record_version": 1}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

# Each of them reads the list.
GET {{base_url}}/api/v1/trades
x-tenant-id: {{own}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:preparator
HTTP 200
[Asserts]
jsonpath "$.items" count == 1

GET {{base_url}}/api/v1/trades
x-tenant-id: {{own}}
x-user-id: {{plain_user}}
x-tenant-roles: tender_admin
HTTP 200

# None of those changed the trade.
GET {{base_url}}/api/v1/trades
x-tenant-id: {{own}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items[0].name" == "Access Civil"
jsonpath "$.items[0].record_version" == 1
jsonpath "$.items[0].retired_at" == null
