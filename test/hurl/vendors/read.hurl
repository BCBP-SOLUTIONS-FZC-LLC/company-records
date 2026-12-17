# GET /api/v1/vendors/{vendor_id} (LLD §4.7): contacts and notes go to a Procurement user and a Tenant Admin and to no
# other reader, trades come by name with their retired flag, and an id of no vendor or of another tenant answers 404.

POST {{base_url}}/api/v1/trades
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
Idempotency-Key: {{newUuid}}
[Options]
variable: tag={{newUuid}}
{"name": "Vendor Read Civil {{tag}}"}
HTTP 201
[Captures]
civil_id: jsonpath "$.id"

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
{
  "name": "Read {{tag}}",
  "trade_ids": ["{{civil_id}}"],
  "contacts": [{"name": "Synthetic Reader", "email": "reader.{{tag}}@example.test"}],
  "notes": "Read note {{tag}}"
}
HTTP 201
[Captures]
vendor_id: jsonpath "$.id"

# A Procurement user at any level and a Tenant Admin read the contacts and notes.
GET {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:preparator
HTTP 200
[Asserts]
jsonpath "$.name" == "Read {{tag}}"
jsonpath "$.trades[0].name" == "Vendor Read Civil {{tag}}"
jsonpath "$.trades[0].retired" == false
jsonpath "$.contacts[0].email" == "reader.{{tag}}@example.test"
jsonpath "$.notes" == "Read note {{tag}}"
jsonpath "$.record_version" == 1

GET {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
HTTP 200
[Asserts]
jsonpath "$.contacts" count == 1
jsonpath "$.notes" == "Read note {{tag}}"

# Every other reader gets the vendor without them.
GET {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.name" == "Read {{tag}}"
jsonpath "$.contacts" not exists
jsonpath "$.notes" not exists
body not contains "reader.{{tag}}"

GET {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:approver
x-tenant-roles: tender_admin
HTTP 200
[Asserts]
jsonpath "$.contacts" not exists
jsonpath "$.notes" not exists

# A retired trade is still named, marked retired.
POST {{base_url}}/api/v1/trades/{{civil_id}}/retire
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
{"record_version": 1}
HTTP 200

GET {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.trades[0].retired" == true

# An id of no vendor, one of another tenant and one that is none.
GET {{base_url}}/api/v1/vendors/{{newUuid}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 404
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "VENDOR_NOT_FOUND"

GET {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{other_tenant}}
x-user-id: {{plain_user}}
HTTP 404
[Asserts]
jsonpath "$.errorCode" == "VENDOR_NOT_FOUND"

GET {{base_url}}/api/v1/vendors/not-a-uuid
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
