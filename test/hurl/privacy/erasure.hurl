# POST /api/v1/privacy/contact-erasures (LLD §4.9, §2.3): a Tenant Admin with a fresh sign-in erases one contact address
# from every client and vendor of the tenant, and from no other tenant. The answer names the records changed. A request
# that is not signed in freshly, not a Tenant Admin, or breaks the schema changes nothing. Every address carries this
# run's tag, so the file owns its records.

# One person is a contact of a client (with a colleague) and of a vendor, and of a client in another tenant.
POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:preparator
Idempotency-Key: {{newUuid}}
[Options]
variable: tag={{newUuid}}
{
  "name": "Erasure Client {{tag}}",
  "kind": "owner",
  "contacts": [
    {"name": "Synthetic Ann", "email": "ann.{{tag}}@example.test"},
    {"name": "Synthetic Bob", "email": "bob.{{tag}}@example.test"}
  ],
  "correspondence_addresses": ["1 Synthetic Road"]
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
  "name": "Erasure Vendor {{tag}}",
  "contacts": [{"name": "Synthetic Ann", "email": "Ann.{{tag}}@Example.Test"}],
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
  "name": "Erasure Other Tenant {{tag}}",
  "kind": "owner",
  "contacts": [{"name": "Synthetic Ann", "email": "ann.{{tag}}@example.test"}]
}
HTTP 201
[Captures]
other_id: jsonpath "$.id"

# A request that is not a Tenant Admin's, or not signed in freshly, changes nothing.
POST {{base_url}}/api/v1/privacy/contact-erasures
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
{"email": "ann.{{tag}}@example.test", "basis": "data_subject_request", "reference": "DSR-NO-SIGN-IN"}
HTTP 401
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "FRESH_AUTHENTICATION_REQUIRED"

POST {{base_url}}/api/v1/privacy/contact-erasures
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
x-auth-time: {{stale_auth_time}}
{"email": "ann.{{tag}}@example.test", "basis": "data_subject_request", "reference": "DSR-STALE"}
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "FRESH_AUTHENTICATION_REQUIRED"

POST {{base_url}}/api/v1/privacy/contact-erasures
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
x-auth-time: {{future_auth_time}}
{"email": "ann.{{tag}}@example.test", "basis": "data_subject_request", "reference": "DSR-FUTURE"}
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "FRESH_AUTHENTICATION_REQUIRED"

POST {{base_url}}/api/v1/privacy/contact-erasures
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-tenant-roles: tender_admin
x-auth-time: {{newDate}}
{"email": "ann.{{tag}}@example.test", "basis": "data_subject_request", "reference": "DSR-TENDER-ADMIN"}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

POST {{base_url}}/api/v1/privacy/contact-erasures
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
x-auth-time: {{newDate}}
{"email": "ann.{{tag}}@example.test", "basis": "data_subject_request", "reference": "DSR-APPROVER"}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "ROLE_INSUFFICIENT"

POST {{base_url}}/api/v1/privacy/contact-erasures
x-auth-time: {{newDate}}
{"email": "ann.{{tag}}@example.test", "basis": "data_subject_request", "reference": "DSR-NO-IDENTITY"}
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "IDENTITY_MISSING"

GET {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:preparator
HTTP 200
[Asserts]
jsonpath "$.record_version" == 1
jsonpath "$.contacts" count == 2

# The Tenant Admin erases the address, written in other letters than the contact's own. The vendor and the client of this
# tenant answer, in kind then id order, and the client of the other tenant is not among them.
POST {{base_url}}/api/v1/privacy/contact-erasures
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
x-auth-time: {{newDate}}
{"email": "ANN.{{tag}}@EXAMPLE.TEST", "basis": "data_subject_request", "reference": "DSR-{{tag}}"}
HTTP 200
[Asserts]
header "Content-Type" startsWith "application/json"
jsonpath "$.erased" count == 2
jsonpath "$.erased[0].record_kind" == "client"
jsonpath "$.erased[0].record_id" == {{client_id}}
jsonpath "$.erased[1].record_kind" == "vendor"
jsonpath "$.erased[1].record_id" == {{vendor_id}}

# The client keeps its colleague, its addresses and its name, at the next version.
GET {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:preparator
HTTP 200
[Asserts]
jsonpath "$.name" == "Erasure Client {{tag}}"
jsonpath "$.record_version" == 2
jsonpath "$.contacts" count == 1
jsonpath "$.contacts[0].email" == "bob.{{tag}}@example.test"
jsonpath "$.correspondence_addresses[0]" == "1 Synthetic Road"

# The vendor keeps its notes and loses its only contact.
GET {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:preparator
HTTP 200
[Asserts]
jsonpath "$.name" == "Erasure Vendor {{tag}}"
jsonpath "$.record_version" == 2
jsonpath "$.contacts" count == 0
jsonpath "$.notes" == "synthetic note"

# The other tenant's client still holds the person.
GET {{base_url}}/api/v1/clients/{{other_id}}
x-tenant-id: {{other_tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:preparator
HTTP 200
[Asserts]
jsonpath "$.record_version" == 1
jsonpath "$.contacts" count == 1

# The contact is gone from the lookup too: a second request finds no record, and the client of the colleague is untouched.
POST {{base_url}}/api/v1/privacy/contact-erasures
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_owner
x-auth-time: {{newDate}}
{"email": "ann.{{tag}}@example.test", "basis": "legal_instruction", "reference": "LI-{{tag}}"}
HTTP 200
[Asserts]
jsonpath "$.erased" count == 0

POST {{base_url}}/api/v1/privacy/contact-erasures
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
x-auth-time: {{newDate}}
{"email": "nobody.{{tag}}@example.test", "basis": "legal_instruction", "reference": "LI-NOBODY"}
HTTP 200
[Asserts]
jsonpath "$.erased" count == 0

GET {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:preparator
HTTP 200
[Asserts]
jsonpath "$.record_version" == 2

# A body that breaks the ContactPrivacyRequest schema is refused before any record is read.
POST {{base_url}}/api/v1/privacy/contact-erasures
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
x-auth-time: {{newDate}}
{"basis": "data_subject_request", "reference": "R"}
HTTP 400
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "VALIDATION_FAILED"
jsonpath "$.validationErrors[0].field" == "email"

POST {{base_url}}/api/v1/privacy/contact-erasures
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
x-auth-time: {{newDate}}
{"email": "not an address", "basis": "data_subject_request", "reference": "R"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
jsonpath "$.validationErrors[0].field" == "email"

POST {{base_url}}/api/v1/privacy/contact-erasures
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
x-auth-time: {{newDate}}
{"email": "ann.{{tag}}@example.test", "basis": "curiosity", "reference": "R"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
jsonpath "$.validationErrors[0].field" == "basis"

POST {{base_url}}/api/v1/privacy/contact-erasures
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
x-auth-time: {{newDate}}
{"email": "ann.{{tag}}@example.test", "basis": "legal_instruction", "reference": ""}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
jsonpath "$.validationErrors[0].field" == "reference"

POST {{base_url}}/api/v1/privacy/contact-erasures
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
x-auth-time: {{newDate}}
{"email": "ann.{{tag}}@example.test", "basis": "legal_instruction", "reference": "R", "name": "Ann"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
jsonpath "$.validationErrors[0].field" == "name"

POST {{base_url}}/api/v1/privacy/contact-erasures
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
x-auth-time: {{newDate}}
Content-Type: text/plain
```
not json
```
HTTP 415
[Asserts]
jsonpath "$.errorCode" == "UNSUPPORTED_MEDIA_TYPE"
