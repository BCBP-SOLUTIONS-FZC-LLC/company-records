# PATCH /api/v1/clients/{client_id} (LLD §4.3 item 5, §4.6): the fields named change and the rest stay, a null clears a
# nullable field, contacts and addresses replace the whole list, and each change moves record_version on by one. A stale
# version, a taken name, a bad rule set and a body that breaks the schema are refused, and the record stays as it was.

POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
[Options]
variable: tag={{newUuid}}
{
  "name": "Edit {{tag}}",
  "kind": "owner",
  "sector": "rail",
  "region": "south",
  "portal_url": "https://portal.example.test/edit",
  "contacts": [{"name": "First Contact", "email": "first.{{tag}}@example.test"}],
  "correspondence_addresses": ["4 Synthetic Road", "5 Synthetic Road"]
}
HTTP 201
[Captures]
client_id: jsonpath "$.id"

POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
{"name": "Edit Neighbour {{tag}}", "kind": "owner"}
HTTP 201

# A Tender/BD user changes the name and sector. The region, portal, contacts and addresses stay.
PATCH {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:preparator
{"record_version": 1, "name": "Edit Renamed {{tag}}", "sector": "road"}
HTTP 200
[Asserts]
jsonpath "$.id" == {{client_id}}
jsonpath "$.name" == "Edit Renamed {{tag}}"
jsonpath "$.sector" == "road"
jsonpath "$.region" == "south"
jsonpath "$.portal_url" == "https://portal.example.test/edit"
jsonpath "$.record_version" == 2
jsonpath "$.contacts" count == 1
jsonpath "$.correspondence_addresses" count == 2

# The contacts replace the whole list, and a null clears the region.
PATCH {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{
  "record_version": 2,
  "region": null,
  "contacts": [
    {"name": "Second Contact", "email": "second.{{tag}}@example.test", "role": "lead"},
    {"name": "Third Contact", "email": "third.{{tag}}@example.test"}
  ],
  "correspondence_addresses": []
}
HTTP 200
[Asserts]
jsonpath "$.region" == null
jsonpath "$.record_version" == 3
jsonpath "$.contacts" count == 2
jsonpath "$.contacts[0].email" == "second.{{tag}}@example.test"
jsonpath "$.contacts[1].name" == "Third Contact"
jsonpath "$.correspondence_addresses" count == 0
body not contains "first.{{tag}}"

# A rule set is set, then cleared with null.
PATCH {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"record_version": 3, "packaging_rules": {"entries": [{"source": "document_role:cover_letter", "format": "pdf_a"}]}}
HTTP 200
[Asserts]
jsonpath "$.packaging_rules.entries[0].source" == "document_role:cover_letter"
jsonpath "$.record_version" == 4

PATCH {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"record_version": 4, "packaging_rules": null}
HTTP 200
[Asserts]
jsonpath "$.packaging_rules" == null
jsonpath "$.record_version" == 5

# A read shows the client as the changes left it.
GET {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 200
[Asserts]
jsonpath "$.name" == "Edit Renamed {{tag}}"
jsonpath "$.record_version" == 5
jsonpath "$.contacts" count == 2

# A stale version is refused with the current one, and changes nothing.
PATCH {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"record_version": 1, "name": "Edit Stale {{tag}}"}
HTTP 409
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "OPTIMISTIC_LOCK_CONFLICT"

GET {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 200
[Asserts]
jsonpath "$.name" == "Edit Renamed {{tag}}"
jsonpath "$.record_version" == 5

# A name another client has, ignoring case.
PATCH {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"record_version": 5, "name": "EDIT NEIGHBOUR {{tag}}"}
HTTP 409
[Asserts]
jsonpath "$.errorCode" == "CLIENT_NAME_TAKEN"

# A rule set that breaks its shape.
PATCH {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"record_version": 5, "packaging_rules": {"entries": [{"source": "Not A Source"}]}}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "PACKAGING_RULES_INVALID"

# The schema: a missing version, a version of 0, a null name, an unknown kind, an unknown field, two contacts sharing an
# address.
PATCH {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"name": "Edit NoVersion {{tag}}"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
body contains "record_version"

PATCH {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"record_version": 0, "name": "Edit Zero {{tag}}"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

PATCH {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"record_version": 5, "name": null}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
body contains "name"

PATCH {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"record_version": 5, "kind": "vendor"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

PATCH {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"record_version": 5, "nickname": "x"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

PATCH {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"record_version": 5, "contacts": [{"name": "A", "email": "dup.{{tag}}@example.test"}, {"name": "B", "email": "DUP.{{tag}}@example.test"}]}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

# An id no client has, another tenant's client, and a path that is no UUID.
PATCH {{base_url}}/api/v1/clients/{{newUuid}}
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"record_version": 1, "name": "Edit Ghost {{tag}}"}
HTTP 404
[Asserts]
jsonpath "$.errorCode" == "CLIENT_NOT_FOUND"

PATCH {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{other_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"record_version": 5, "name": "Edit Foreign {{tag}}"}
HTTP 404
[Asserts]
jsonpath "$.errorCode" == "CLIENT_NOT_FOUND"

PATCH {{base_url}}/api/v1/clients/not-a-uuid
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"record_version": 1, "name": "Edit Path {{tag}}"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
