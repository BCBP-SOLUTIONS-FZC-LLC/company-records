# POST /api/v1/trades (LLD §4.7, §2.8): the main path for a Procurement approver and a Tenant Admin, the idempotency key
# (LLD §4.3), the name rule and the schema refusals. The file runs in a tenant of its own, so its names cannot meet
# those of another file. Departments are {{dept_procurement}} (Procurement).

# A Procurement approver adds a trade; the name is trimmed.
POST {{base_url}}/api/v1/trades
x-tenant-id: {{own}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{key_approver}}
[Options]
variable: own={{newUuid}}
variable: key_approver={{newUuid}}
{"name": "  Civil works  "}
HTTP 201
[Captures]
trade_id: jsonpath "$.id"
[Asserts]
header "Idempotent-Replayed" not exists
jsonpath "$.id" isString
jsonpath "$.name" == "Civil works"
jsonpath "$.retired_at" == null
jsonpath "$.record_version" == 1
jsonpath "$.created_at" isString
jsonpath "$.updated_at" isString

# The same key and body replays the stored status with the trade as it stands, marked as a replay.
POST {{base_url}}/api/v1/trades
x-tenant-id: {{own}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{key_approver}}
{"name": "  Civil works  "}
HTTP 201
[Asserts]
header "Idempotent-Replayed" == "true"
jsonpath "$.id" == {{trade_id}}
jsonpath "$.record_version" == 1

# The same key with another body is refused.
POST {{base_url}}/api/v1/trades
x-tenant-id: {{own}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{key_approver}}
{"name": "Electrical"}
HTTP 422
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "IDEMPOTENCY_KEY_REUSED"

# A Tenant Admin adds one too, and a name of 100 characters is the longest.
POST {{base_url}}/api/v1/trades
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
Idempotency-Key: {{newUuid}}
{"name": "Plant hire"}
HTTP 201
[Asserts]
jsonpath "$.name" == "Plant hire"

POST {{base_url}}/api/v1/trades
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
Idempotency-Key: {{newUuid}}
{"name": "0123456789012345678901234567890123456789012345678901234567890123456789012345678901234567890123456789"}
HTTP 201

# A name taken by another trade of the tenant is refused, ignoring case.
POST {{base_url}}/api/v1/trades
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
Idempotency-Key: {{newUuid}}
{"name": "CIVIL WORKS"}
HTTP 409
[Asserts]
jsonpath "$.errorCode" == "TRADE_NAME_TAKEN"

# Another tenant may use the same name.
POST {{base_url}}/api/v1/trades
x-tenant-id: {{other_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
Idempotency-Key: {{newUuid}}
{"name": "Civil works {{own}}"}
HTTP 201

# A missing key, and a key of 7 characters, answer 400.
POST {{base_url}}/api/v1/trades
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
{"name": "No key"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
body contains "Idempotency-Key"

POST {{base_url}}/api/v1/trades
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
Idempotency-Key: 1234567
{"name": "Short key"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

# A body that breaks the schema answers 400 and names the field: no name, an empty name, spaces only, 101 characters,
# a null name, an unknown field.
POST {{base_url}}/api/v1/trades
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
Idempotency-Key: {{newUuid}}
{}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
body contains "name"

POST {{base_url}}/api/v1/trades
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
Idempotency-Key: {{newUuid}}
{"name": ""}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

POST {{base_url}}/api/v1/trades
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
Idempotency-Key: {{newUuid}}
{"name": "     "}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
body contains "name"

POST {{base_url}}/api/v1/trades
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
Idempotency-Key: {{newUuid}}
{"name": "01234567890123456789012345678901234567890123456789012345678901234567890123456789012345678901234567890"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

POST {{base_url}}/api/v1/trades
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
Idempotency-Key: {{newUuid}}
{"name": null}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

POST {{base_url}}/api/v1/trades
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
Idempotency-Key: {{newUuid}}
{"name": "Extra field", "colour": "red"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

# A body that is not JSON.
POST {{base_url}}/api/v1/trades
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
Idempotency-Key: {{newUuid}}
Content-Type: application/json
```
{not json
```
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

# A body that is not application/json.
POST {{base_url}}/api/v1/trades
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
Idempotency-Key: {{newUuid}}
Content-Type: text/plain
```
{"name": "Plain"}
```
HTTP 415
[Asserts]
jsonpath "$.errorCode" == "UNSUPPORTED_MEDIA_TYPE"
