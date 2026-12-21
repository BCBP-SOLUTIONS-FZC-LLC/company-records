# GET /api/v1/clients/{client_id} (LLD §4.6 items 1 and 3): contacts are shown to a Tender/BD user, a Contracts user, a
# Tender Admin and a Tenant Admin, and left out for any other member. An unknown id, another tenant's client and a path
# that is no UUID are refused. Departments: {{dept_bd}} Tender/BD, {{dept_contracts}} Contracts, {{dept_procurement}}
# Procurement.

POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
[Options]
variable: tag={{newUuid}}
{
  "name": "Read {{tag}}",
  "kind": "owner",
  "sector": "water",
  "contacts": [{"name": "Synthetic Reader", "email": "reader.{{tag}}@example.test"}],
  "correspondence_addresses": ["2 Synthetic Road"]
}
HTTP 201
[Captures]
client_id: jsonpath "$.id"

# A Tender Admin reads the client with its contacts.
GET {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 200
[Asserts]
header "Content-Type" startsWith "application/json"
jsonpath "$.id" == {{client_id}}
jsonpath "$.name" == "Read {{tag}}"
jsonpath "$.sector" == "water"
jsonpath "$.record_version" == 1
jsonpath "$.contacts[0].name" == "Synthetic Reader"
jsonpath "$.contacts[0].email" == "reader.{{tag}}@example.test"
jsonpath "$.correspondence_addresses[0]" == "2 Synthetic Road"

# A Tender/BD user, a Contracts user and a Tenant Admin read them too.
GET {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:preparator
HTTP 200
[Asserts]
jsonpath "$.contacts" count == 1

GET {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_contracts}}:reviewer
HTTP 200
[Asserts]
jsonpath "$.contacts" count == 1

GET {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-tenant-roles: tenant_admin
HTTP 200
[Asserts]
jsonpath "$.contacts" count == 1
jsonpath "$.correspondence_addresses" count == 1

# A Procurement user reads the client, with no contacts and no addresses.
GET {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
HTTP 200
[Asserts]
jsonpath "$.id" == {{client_id}}
jsonpath "$.name" == "Read {{tag}}"
jsonpath "$.contacts" not exists
jsonpath "$.correspondence_addresses" not exists
body not contains "reader.{{tag}}"

# So does a member with no department.
GET {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.contacts" not exists
jsonpath "$.correspondence_addresses" not exists

# An id no client has.
GET {{base_url}}/api/v1/clients/{{newUuid}}
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 404
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "CLIENT_NOT_FOUND"

# Another tenant's client is no client here, whatever the caller's role.
GET {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{other_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin,tenant_admin
HTTP 404
[Asserts]
jsonpath "$.errorCode" == "CLIENT_NOT_FOUND"

# A path that is no UUID.
GET {{base_url}}/api/v1/clients/not-a-uuid
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
body contains "client_id"
