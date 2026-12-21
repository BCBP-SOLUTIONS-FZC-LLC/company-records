# POST /api/v1/clients (LLD §4.6): the main path for a Tender/BD user and a Tender Admin, the idempotency key
# (LLD §4.3), the name rule, the schema and packaging refusals. Every name carries this run's tag, so the file owns its
# records. Departments are {{dept_bd}} (Tender/BD) and {{dept_procurement}}.

# A Tender/BD user creates a client with contacts; the answer carries them, encrypted at rest and decrypted for this reader.
POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:preparator
Idempotency-Key: {{key_bd}}
[Options]
variable: tag={{newUuid}}
variable: key_bd={{newUuid}}
variable: key_admin={{newUuid}}
{
  "name": "Create BD {{tag}}",
  "kind": "owner",
  "sector": "energy",
  "region": "north",
  "portal_url": "https://portal.example.test/tenders",
  "contacts": [{"name": "Synthetic Contact", "email": "contact.{{tag}}@example.test", "phone": "+100000000", "role": "buyer"}],
  "correspondence_addresses": ["1 Synthetic Road"]
}
HTTP 201
[Captures]
bd_id: jsonpath "$.id"
[Asserts]
header "Idempotent-Replayed" not exists
jsonpath "$.id" isString
jsonpath "$.name" == "Create BD {{tag}}"
jsonpath "$.kind" == "owner"
jsonpath "$.sector" == "energy"
jsonpath "$.region" == "north"
jsonpath "$.portal_url" == "https://portal.example.test/tenders"
jsonpath "$.packaging_rules" == null
jsonpath "$.archived_at" == null
jsonpath "$.record_version" == 1
jsonpath "$.contacts" count == 1
jsonpath "$.contacts[0].email" == "contact.{{tag}}@example.test"
jsonpath "$.correspondence_addresses[0]" == "1 Synthetic Road"

# The same key and body replays the stored status with the client as it stands, marked as a replay.
POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:preparator
Idempotency-Key: {{key_bd}}
{
  "name": "Create BD {{tag}}",
  "kind": "owner",
  "sector": "energy",
  "region": "north",
  "portal_url": "https://portal.example.test/tenders",
  "contacts": [{"name": "Synthetic Contact", "email": "contact.{{tag}}@example.test", "phone": "+100000000", "role": "buyer"}],
  "correspondence_addresses": ["1 Synthetic Road"]
}
HTTP 201
[Asserts]
header "Idempotent-Replayed" == "true"
jsonpath "$.id" == {{bd_id}}
jsonpath "$.record_version" == 1

# The same key with another body is refused.
POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:preparator
Idempotency-Key: {{key_bd}}
{"name": "Create Other {{tag}}", "kind": "owner"}
HTTP 422
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "IDEMPOTENCY_KEY_REUSED"

# A Tender Admin creates a consultant with only the required fields; the lists are empty and the rest null.
POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{key_admin}}
{"name": "Create Admin {{tag}}", "kind": "consultant"}
HTTP 201
[Asserts]
jsonpath "$.kind" == "consultant"
jsonpath "$.sector" == null
jsonpath "$.region" == null
jsonpath "$.portal_url" == null
jsonpath "$.packaging_rules" == null
jsonpath "$.contacts" count == 0
jsonpath "$.correspondence_addresses" count == 0
jsonpath "$.record_version" == 1

# A valid packaging rule set is stored and returned.
POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
{
  "name": "Create Rules {{tag}}",
  "kind": "owner",
  "packaging_rules": {
    "entries": [{"source": "deliverable:technical_offer", "folder": "Technical/Offer", "file_name": "{tender_reference}-{n}", "format": "pdf"}],
    "max_file_bytes": 2097152
  }
}
HTTP 201
[Asserts]
jsonpath "$.packaging_rules.entries" count == 1
jsonpath "$.packaging_rules.entries[0].source" == "deliverable:technical_offer"
jsonpath "$.packaging_rules.entries[0].format" == "pdf"
jsonpath "$.packaging_rules.max_file_bytes" == 2097152

# A name taken by another client of the tenant is refused, ignoring case.
POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
{"name": "CREATE ADMIN {{tag}}", "kind": "owner"}
HTTP 409
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "CLIENT_NAME_TAKEN"

# Another tenant may use the same name.
POST {{base_url}}/api/v1/clients
x-tenant-id: {{other_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
{"name": "Create Admin {{tag}}", "kind": "owner"}
HTTP 201

# A missing key, and a key of 7 or 129 characters, answer 400 naming the header.
POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"name": "Create NoKey {{tag}}", "kind": "owner"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
body contains "Idempotency-Key"

POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: 1234567
{"name": "Create ShortKey {{tag}}", "kind": "owner"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: 1234567890123456789012345678901234567890123456789012345678901234567890123456789012345678901234567890123456789012345678901234567890
{"name": "Create LongKey {{tag}}", "kind": "owner"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

# A body that breaks the schema answers 400 and names the field: a missing name, an unknown kind, an http portal, an
# unknown field, a repeated contact address ignoring case, and a contact without an email.
POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
{"kind": "owner"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
body contains "name"

POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
{"name": "Create Kind {{tag}}", "kind": "vendor"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
body contains "kind"

POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
{"name": "Create Portal {{tag}}", "kind": "owner", "portal_url": "http://portal.example.test"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
body contains "portal_url"

POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
{"name": "Create Extra {{tag}}", "kind": "owner", "nickname": "x"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
{
  "name": "Create Dup {{tag}}",
  "kind": "owner",
  "contacts": [
    {"name": "One", "email": "same.{{tag}}@example.test"},
    {"name": "Two", "email": "SAME.{{tag}}@example.test"}
  ]
}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
body contains "contacts[1].email"

POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
{"name": "Create NoEmail {{tag}}", "kind": "owner", "contacts": [{"name": "One"}]}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

# A body that is not JSON.
POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
Content-Type: application/json
```
{not json
```
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

# A rule set that breaks the PackagingRules shape answers 422 and names the path: a source of no known shape, an
# unknown format, an unknown field.
POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
{"name": "Create BadSource {{tag}}", "kind": "owner", "packaging_rules": {"entries": [{"source": "Not A Source"}]}}
HTTP 422
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "PACKAGING_RULES_INVALID"

POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
{"name": "Create BadFormat {{tag}}", "kind": "owner", "packaging_rules": {"entries": [{"source": "deliverable:a", "format": "docx"}]}}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "PACKAGING_RULES_INVALID"

POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
{"name": "Create BadField {{tag}}", "kind": "owner", "packaging_rules": {"unknown": 1}}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "PACKAGING_RULES_INVALID"

# A refused create stored nothing: the rejected names do not exist.
GET {{base_url}}/api/v1/clients?name_prefix=Create%20Bad
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 200
[Asserts]
jsonpath "$.items" count == 0
