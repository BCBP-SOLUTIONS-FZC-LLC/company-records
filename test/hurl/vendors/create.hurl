# POST /api/v1/vendors (LLD §4.7, §4.3): the main path for a Procurement user at any level, the idempotency key, the
# trades, client approvals and prequalification documents a vendor names, and the schema refusals. Document versions
# starting 0000000b are vendor prequalification documents for the Tender Service stub; 0000000c0001 is in quarantine,
# 0000000f0001 is still being scanned, 0000000f0002 is blocked by the scan, 0000000d0001 makes the Tender Service answer 503, 00000000-0000-4000-8000-0000000000ff is unknown and any other id is
# a document of another purpose. Every name carries this run's tag, so the file owns its records.

POST {{base_url}}/api/v1/trades
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
Idempotency-Key: {{newUuid}}
[Options]
variable: tag={{newUuid}}
{"name": "Vendor Create Civil {{tag}}"}
HTTP 201
[Captures]
civil_id: jsonpath "$.id"

POST {{base_url}}/api/v1/trades
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
Idempotency-Key: {{newUuid}}
{"name": "Vendor Create Retired {{tag}}"}
HTTP 201
[Captures]
retired_id: jsonpath "$.id"

POST {{base_url}}/api/v1/trades/{{retired_id}}/retire
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
{"record_version": 1}
HTTP 200

POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
{"name": "Vendor Create Client {{tag}}", "kind": "owner"}
HTTP 201
[Captures]
client_id: jsonpath "$.id"

# A Procurement user at the lowest level adds a vendor with everything the schema allows.
POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:preparator
Idempotency-Key: {{key_one}}
[Options]
variable: key_one={{newUuid}}
{
  "name": "  Create One {{tag}} ",
  "erp_reference": "ERP-{{tag}}",
  "trade_ids": ["{{civil_id}}", "{{civil_id}}"],
  "client_approvals": {"{{client_id}}": "pending_prequalification"},
  "prequalified_until": "2027-06-30",
  "prequalification_document_ids": ["00000000-0000-4000-8000-0000000b0001", "00000000-0000-4000-8000-0000000b0001"],
  "contacts": [{"name": "Synthetic Vendor Contact", "email": "vendor.{{tag}}@example.test", "phone": "+100000001", "role": "sales"}],
  "notes": "Synthetic note {{tag}}"
}
HTTP 201
[Captures]
vendor_id: jsonpath "$.id"
[Asserts]
header "Idempotent-Replayed" not exists
jsonpath "$.id" isString
jsonpath "$.name" == "Create One {{tag}}"
jsonpath "$.erp_reference" == "ERP-{{tag}}"
jsonpath "$.trades" count == 1
jsonpath "$.trades[0].id" == {{civil_id}}
jsonpath "$.trades[0].name" == "Vendor Create Civil {{tag}}"
jsonpath "$.trades[0].retired" == false
jsonpath "$.client_approvals['{{client_id}}']" == "pending_prequalification"
jsonpath "$.prequalified_until" == "2027-06-30"
jsonpath "$.prequalification_document_ids" count == 1
jsonpath "$.contacts" count == 1
jsonpath "$.contacts[0].email" == "vendor.{{tag}}@example.test"
jsonpath "$.notes" == "Synthetic note {{tag}}"
jsonpath "$.archived_at" == null
jsonpath "$.record_version" == 1

# The same key and body replays the stored status with the vendor as it stands, marked as a replay.
POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:preparator
Idempotency-Key: {{key_one}}
{
  "name": "  Create One {{tag}} ",
  "erp_reference": "ERP-{{tag}}",
  "trade_ids": ["{{civil_id}}", "{{civil_id}}"],
  "client_approvals": {"{{client_id}}": "pending_prequalification"},
  "prequalified_until": "2027-06-30",
  "prequalification_document_ids": ["00000000-0000-4000-8000-0000000b0001", "00000000-0000-4000-8000-0000000b0001"],
  "contacts": [{"name": "Synthetic Vendor Contact", "email": "vendor.{{tag}}@example.test", "phone": "+100000001", "role": "sales"}],
  "notes": "Synthetic note {{tag}}"
}
HTTP 201
[Asserts]
header "Idempotent-Replayed" == "true"
jsonpath "$.id" == {{vendor_id}}

# The same key with another body is refused.
POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:preparator
Idempotency-Key: {{key_one}}
{"name": "Create Other {{tag}}"}
HTTP 422
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "IDEMPOTENCY_KEY_REUSED"

# A vendor with the name only has empty lists and nulls.
POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
{"name": "Create Bare {{tag}}"}
HTTP 201
[Asserts]
jsonpath "$.erp_reference" == null
jsonpath "$.trades" count == 0
jsonpath "$.client_approvals" isEmpty
jsonpath "$.prequalified_until" == null
jsonpath "$.prequalification_document_ids" count == 0
jsonpath "$.contacts" count == 0
jsonpath "$.notes" == null
jsonpath "$.record_version" == 1

# A name taken by another vendor of the tenant is refused, ignoring case. Another tenant may use it.
POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
{"name": "CREATE ONE {{tag}}"}
HTTP 409
[Asserts]
jsonpath "$.errorCode" == "VENDOR_NAME_TAKEN"

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{other_tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
{"name": "Create One {{tag}}"}
HTTP 201

# A refused create releases its key, so the key is free for the corrected request.
POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{key_retry}}
[Options]
variable: key_retry={{newUuid}}
{"name": "Create Retry {{tag}}", "trade_ids": ["{{newUuid}}"]}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "TRADE_REFERENCE_INVALID"

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{key_retry}}
{"name": "Create Retry {{tag}}", "trade_ids": ["{{civil_id}}"]}
HTTP 201
[Asserts]
header "Idempotent-Replayed" not exists
jsonpath "$.trades" count == 1

# A trade that is unknown, one that is retired and one of another tenant are refused and listed by id.
POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
{"name": "Create Retired {{tag}}", "trade_ids": ["{{civil_id}}", "{{retired_id}}"]}
HTTP 422
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "TRADE_REFERENCE_INVALID"
jsonpath "$.trade_ids" count == 1
jsonpath "$.trade_ids[0]" == "{{retired_id}}"

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{other_tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
{"name": "Create Foreign Trade {{tag}}", "trade_ids": ["{{civil_id}}"]}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "TRADE_REFERENCE_INVALID"

# A client that is unknown, one of another tenant and a key that is no id are refused with the same code.
POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
{"name": "Create Unknown Client {{tag}}", "client_approvals": {"{{newUuid}}": "approved"}}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "CLIENT_REFERENCE_INVALID"
jsonpath "$.client_ids" count == 1

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{other_tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
{"name": "Create Foreign Client {{tag}}", "client_approvals": {"{{client_id}}": "approved"}}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "CLIENT_REFERENCE_INVALID"

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
{"name": "Create Bad Client Key {{tag}}", "client_approvals": {"not-an-id": "approved"}}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "CLIENT_REFERENCE_INVALID"

# A document version the Tender Service does not know, one of another purpose and one in quarantine are refused and
# listed by id; a Tender Service that is down answers 503 and writes nothing.
POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
{"name": "Create Unknown Document {{tag}}", "prequalification_document_ids": ["00000000-0000-4000-8000-0000000000ff"]}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "DOCUMENT_REFERENCE_INVALID"
jsonpath "$.document_version_ids[0]" == "00000000-0000-4000-8000-0000000000ff"

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
{"name": "Create Other Purpose {{tag}}", "prequalification_document_ids": ["00000000-0000-4000-8000-0000000a0001"]}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "DOCUMENT_REFERENCE_INVALID"

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
{"name": "Create Quarantined {{tag}}", "prequalification_document_ids": ["00000000-0000-4000-8000-0000000c0001"]}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "DOCUMENT_REFERENCE_INVALID"

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
{"name": "Create Peer Down {{tag}}", "prequalification_document_ids": ["00000000-0000-4000-8000-0000000d0001"]}
HTTP 503
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "DOCUMENT_CHECK_UNAVAILABLE"

# A file is named once its malware scan is clean: a running scan answers 409, and a blocked file 422.
POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
{"name": "Create Scanning {{tag}}", "prequalification_document_ids": ["00000000-0000-4000-8000-0000000f0001"]}
HTTP 409
[Asserts]
jsonpath "$.errorCode" == "DOCUMENT_SCAN_PENDING"
jsonpath "$.document_version_ids[0]" == "00000000-0000-4000-8000-0000000f0001"

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
{"name": "Create Unscannable {{tag}}", "prequalification_document_ids": ["00000000-0000-4000-8000-0000000f0002"]}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "DOCUMENT_REFERENCE_INVALID"

GET {{base_url}}/api/v1/vendors?name_prefix=Create%20Peer%20Down%20{{tag}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 0

# A missing key, and a key of 7 characters, answer 400 naming the header.
POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"name": "Create NoKey {{tag}}"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
body contains "Idempotency-Key"

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: 1234567
{"name": "Create ShortKey {{tag}}"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

# A body that breaks the schema answers 400 and names the field.
POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
{}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
body contains "name"

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
{"name": "   "}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
body contains "name"

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
{"name": "Create Status {{tag}}", "client_approvals": {"{{client_id}}": "maybe"}}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
body contains "client_approvals"

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
{"name": "Create Date {{tag}}", "prequalified_until": "30/06/2027"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
body contains "prequalified_until"

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
{"name": "Create TradeId {{tag}}", "trade_ids": ["not-a-uuid"]}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
body contains "trade_ids"

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
{"name": "Create DocId {{tag}}", "prequalification_document_ids": ["not-a-uuid"]}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
body contains "prequalification_document_ids"

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
{"name": "Create Extra {{tag}}", "nickname": "x"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
{
  "name": "Create Dup {{tag}}",
  "contacts": [
    {"name": "One", "email": "same.{{tag}}@example.test"},
    {"name": "Two", "email": "SAME.{{tag}}@example.test"}
  ]
}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
body contains "contacts[1].email"

# A body that is not JSON.
POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
Content-Type: application/json
```
{not json
```
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
