# POST /api/v1/privacy/contact-access-requests (LLD §4.9, §2.3): a Tenant Admin with a fresh sign-in reads the contact of
# an address from every client and vendor of the tenant that holds it, and from no other tenant. The records are not
# changed. A request that is not signed in freshly, not a Tenant Admin, or breaks the schema reads nothing. Every address
# carries this run's tag, so the file owns its records.

POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:preparator
Idempotency-Key: {{newUuid}}
[Options]
variable: tag={{newUuid}}
{
  "name": "Access Client {{tag}}",
  "kind": "owner",
  "contacts": [
    {"name": "Synthetic Ann", "email": "ann.{{tag}}@example.test", "phone": "+100000000", "role": "buyer"},
    {"name": "Synthetic Bob", "email": "bob.{{tag}}@example.test"}
  ]
}
HTTP 201
[Captures]
client_id: jsonpath "$.id"

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:preparator
Idempotency-Key: {{newUuid}}
{
  "name": "Access Vendor {{tag}}",
  "contacts": [{"name": "Synthetic Ann Vendor", "email": "Ann.{{tag}}@Example.Test"}],
  "notes": "synthetic note"
}
HTTP 201
[Captures]
vendor_id: jsonpath "$.id"

POST {{base_url}}/api/v1/clients
x-tenant-id: {{other_tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:preparator
Idempotency-Key: {{newUuid}}
{
  "name": "Access Other Tenant {{tag}}",
  "kind": "owner",
  "contacts": [{"name": "Synthetic Ann", "email": "ann.{{tag}}@example.test"}]
}
HTTP 201

# The Tenant Admin reads the contact of each record that holds the address, written in other letters.
POST {{base_url}}/api/v1/privacy/contact-access-requests
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
x-auth-time: {{newDate}}
{"email": "ANN.{{tag}}@EXAMPLE.TEST", "basis": "data_subject_request", "reference": "DSR-{{tag}}"}
HTTP 200
[Asserts]
header "Content-Type" startsWith "application/json"
jsonpath "$.records" count == 2
jsonpath "$.records[0].record_kind" == "client"
jsonpath "$.records[0].record_id" == {{client_id}}
jsonpath "$.records[0].record_name" == "Access Client {{tag}}"
jsonpath "$.records[0].contact.name" == "Synthetic Ann"
jsonpath "$.records[0].contact.email" == "ann.{{tag}}@example.test"
jsonpath "$.records[0].contact.phone" == "+100000000"
jsonpath "$.records[0].contact.role" == "buyer"
jsonpath "$.records[1].record_kind" == "vendor"
jsonpath "$.records[1].record_id" == {{vendor_id}}
jsonpath "$.records[1].record_name" == "Access Vendor {{tag}}"
jsonpath "$.records[1].contact.name" == "Synthetic Ann Vendor"
jsonpath "$.records[1].contact.email" == "Ann.{{tag}}@Example.Test"

# The tenant owner reads too, and an address no record holds gives an empty list.
POST {{base_url}}/api/v1/privacy/contact-access-requests
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_owner
x-auth-time: {{newDate}}
{"email": "nobody.{{tag}}@example.test", "basis": "legal_instruction", "reference": "LI-NOBODY"}
HTTP 200
[Asserts]
jsonpath "$.records" count == 0

# Nothing was changed.
GET {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:preparator
HTTP 200
[Asserts]
jsonpath "$.record_version" == 1
jsonpath "$.contacts" count == 2

GET {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:preparator
HTTP 200
[Asserts]
jsonpath "$.record_version" == 1
jsonpath "$.contacts" count == 1

# A request that is not signed in freshly, or not a Tenant Admin's, reads nothing.
POST {{base_url}}/api/v1/privacy/contact-access-requests
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
{"email": "ann.{{tag}}@example.test", "basis": "data_subject_request", "reference": "DSR-NO-SIGN-IN"}
HTTP 401
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "FRESH_AUTHENTICATION_REQUIRED"

POST {{base_url}}/api/v1/privacy/contact-access-requests
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
x-auth-time: {{stale_auth_time}}
{"email": "ann.{{tag}}@example.test", "basis": "data_subject_request", "reference": "DSR-STALE"}
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "FRESH_AUTHENTICATION_REQUIRED"

POST {{base_url}}/api/v1/privacy/contact-access-requests
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-tenant-roles: tender_admin
x-auth-time: {{newDate}}
{"email": "ann.{{tag}}@example.test", "basis": "data_subject_request", "reference": "DSR-TENDER-ADMIN"}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

POST {{base_url}}/api/v1/privacy/contact-access-requests
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
x-auth-time: {{newDate}}
{"email": "ann.{{tag}}@example.test", "basis": "data_subject_request", "reference": "DSR-APPROVER"}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

POST {{base_url}}/api/v1/privacy/contact-access-requests
x-auth-time: {{newDate}}
{"email": "ann.{{tag}}@example.test", "basis": "data_subject_request", "reference": "DSR-NO-IDENTITY"}
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "IDENTITY_MISSING"

# A body that breaks the ContactPrivacyRequest schema is refused.
POST {{base_url}}/api/v1/privacy/contact-access-requests
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
x-auth-time: {{newDate}}
{"email": "ann.{{tag}}@example.test", "reference": "R"}
HTTP 400
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "VALIDATION_FAILED"
jsonpath "$.validationErrors[0].field" == "basis"

POST {{base_url}}/api/v1/privacy/contact-access-requests
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
x-auth-time: {{newDate}}
{"email": "ann.{{tag}}@example.test", "basis": "legal_instruction"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
jsonpath "$.validationErrors[0].field" == "reference"

POST {{base_url}}/api/v1/privacy/contact-access-requests
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
x-auth-time: {{newDate}}
{"email": "ann", "basis": "legal_instruction", "reference": "R"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
jsonpath "$.validationErrors[0].field" == "email"
