# PATCH /api/v1/vendors/{vendor_id} (LLD §4.7, §4.3): a list field replaces the whole list, a change of nothing writes
# nothing, the version is checked before the state, only newly named trades, clients and documents are checked, and an
# archived vendor is still edited. Every name carries this run's tag.

POST {{base_url}}/api/v1/trades
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
Idempotency-Key: {{newUuid}}
[Options]
variable: tag={{newUuid}}
{"name": "Vendor Edit Civil {{tag}}"}
HTTP 201
[Captures]
civil_id: jsonpath "$.id"

POST {{base_url}}/api/v1/trades
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
Idempotency-Key: {{newUuid}}
{"name": "Vendor Edit Plant {{tag}}"}
HTTP 201
[Captures]
plant_id: jsonpath "$.id"

POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
{"name": "Vendor Edit Client {{tag}}", "kind": "owner"}
HTTP 201
[Captures]
client_id: jsonpath "$.id"

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
{
  "name": "Edit {{tag}}",
  "trade_ids": ["{{civil_id}}"],
  "contacts": [{"name": "Synthetic Editor", "email": "editor.{{tag}}@example.test"}],
  "notes": "First note"
}
HTTP 201
[Captures]
vendor_id: jsonpath "$.id"

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
{"name": "Edit Neighbour {{tag}}"}
HTTP 201

# A rename and a replaced trade list raise the version once, and leave the contacts and notes as they were.
PATCH {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:preparator
{"record_version": 1, "name": " Edit Renamed {{tag}} ", "trade_ids": ["{{plant_id}}"]}
HTTP 200
[Asserts]
jsonpath "$.name" == "Edit Renamed {{tag}}"
jsonpath "$.trades" count == 1
jsonpath "$.trades[0].id" == {{plant_id}}
jsonpath "$.contacts" count == 1
jsonpath "$.notes" == "First note"
jsonpath "$.record_version" == 2

# Approvals, a date, documents, contacts and notes are replaced, and a null clears the ERP reference and the date.
PATCH {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{
  "record_version": 2,
  "erp_reference": "ERP-{{tag}}",
  "client_approvals": {"{{client_id}}": "approved"},
  "prequalified_until": "2027-01-31",
  "prequalification_document_ids": ["00000000-0000-4000-8000-0000000b0002"],
  "contacts": [{"name": "Synthetic Replacement", "email": "replacement.{{tag}}@example.test"}],
  "notes": "Second note"
}
HTTP 200
[Asserts]
jsonpath "$.erp_reference" == "ERP-{{tag}}"
jsonpath "$.client_approvals['{{client_id}}']" == "approved"
jsonpath "$.prequalified_until" == "2027-01-31"
jsonpath "$.prequalification_document_ids" count == 1
jsonpath "$.contacts" count == 1
jsonpath "$.contacts[0].email" == "replacement.{{tag}}@example.test"
jsonpath "$.notes" == "Second note"
jsonpath "$.record_version" == 3

PATCH {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 3, "erp_reference": null, "prequalified_until": null, "trade_ids": [], "contacts": [], "notes": null}
HTTP 200
[Asserts]
jsonpath "$.erp_reference" == null
jsonpath "$.prequalified_until" == null
jsonpath "$.trades" count == 0
jsonpath "$.contacts" count == 0
jsonpath "$.notes" == null
jsonpath "$.record_version" == 4

# An edit that changes nothing answers 200 and leaves the version where it was, even when the body repeats a field.
PATCH {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 4, "name": "Edit Renamed {{tag}}", "trade_ids": []}
HTTP 200
[Asserts]
jsonpath "$.record_version" == 4

# A stale version is refused with the current one, and changes nothing.
PATCH {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 1, "name": "Edit Stale {{tag}}"}
HTTP 409
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "OPTIMISTIC_LOCK_CONFLICT"
jsonpath "$.current_record_version" == 4

# A name another vendor holds is refused, ignoring case.
PATCH {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 4, "name": "EDIT NEIGHBOUR {{tag}}"}
HTTP 409
[Asserts]
jsonpath "$.errorCode" == "VENDOR_NAME_TAKEN"

# A retired trade cannot be newly named, and a vendor that already names it keeps it.
POST {{base_url}}/api/v1/trades/{{civil_id}}/retire
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
{"record_version": 1}
HTTP 200

PATCH {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 4, "trade_ids": ["{{civil_id}}"]}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "TRADE_REFERENCE_INVALID"
jsonpath "$.trade_ids[0]" == "{{civil_id}}"

PATCH {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 4, "trade_ids": ["{{plant_id}}"]}
HTTP 200
[Asserts]
jsonpath "$.trades[0].id" == {{plant_id}}
jsonpath "$.record_version" == 5

POST {{base_url}}/api/v1/trades/{{plant_id}}/retire
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
{"record_version": 1}
HTTP 200

PATCH {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 5, "trade_ids": ["{{plant_id}}"], "notes": "Kept the retired trade"}
HTTP 200
[Asserts]
jsonpath "$.trades[0].id" == {{plant_id}}
jsonpath "$.trades[0].retired" == true
jsonpath "$.notes" == "Kept the retired trade"
jsonpath "$.record_version" == 6

# A client that is unknown and a document the Tender Service refuses answer 422; a Tender Service that is down answers 503.
PATCH {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 6, "client_approvals": {"{{newUuid}}": "approved"}}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "CLIENT_REFERENCE_INVALID"

PATCH {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 6, "prequalification_document_ids": ["00000000-0000-4000-8000-0000000c0001"]}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "DOCUMENT_REFERENCE_INVALID"

PATCH {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 6, "prequalification_document_ids": ["00000000-0000-4000-8000-0000000d0001"]}
HTTP 503
[Asserts]
jsonpath "$.errorCode" == "DOCUMENT_CHECK_UNAVAILABLE"

PATCH {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 6, "prequalification_document_ids": ["00000000-0000-4000-8000-0000000f0001"]}
HTTP 409
[Asserts]
jsonpath "$.errorCode" == "DOCUMENT_SCAN_PENDING"

PATCH {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 6, "prequalification_document_ids": ["00000000-0000-4000-8000-0000000f0002"]}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "DOCUMENT_REFERENCE_INVALID"

# Nothing of that changed the vendor.
GET {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
HTTP 200
[Asserts]
jsonpath "$.record_version" == 6
jsonpath "$.client_approvals['{{client_id}}']" == "approved"
jsonpath "$.prequalification_document_ids" count == 1

# A body without a version, a version below 1, a name that is empty, an unknown field and an id that is none.
PATCH {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"name": "No version {{tag}}"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
body contains "record_version"

PATCH {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 0, "name": "Zero {{tag}}"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

PATCH {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 6, "name": ""}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

PATCH {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 6, "nickname": "x"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

PATCH {{base_url}}/api/v1/vendors/not-a-uuid
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 1, "name": "Nowhere {{tag}}"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

# A vendor that does not exist, and one of another tenant, answer 404.
PATCH {{base_url}}/api/v1/vendors/{{newUuid}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 1, "name": "Nowhere {{tag}}"}
HTTP 404
[Asserts]
jsonpath "$.errorCode" == "VENDOR_NOT_FOUND"

PATCH {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{other_tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 6, "name": "Taken over {{tag}}"}
HTTP 404
[Asserts]
jsonpath "$.errorCode" == "VENDOR_NOT_FOUND"
