# PATCH /api/v1/trades/{trade_id}, POST .../retire and POST .../restore (LLD §4.7, §2.8): a rename, one that changes
# nothing, a stale version with the current one named, a retirement and a return with their state refusals, and a
# retired trade that is renamed. The file runs in a tenant of its own.

POST {{base_url}}/api/v1/trades
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
Idempotency-Key: {{newUuid}}
[Options]
variable: own={{newUuid}}
{"name": "Edit Civil"}
HTTP 201
[Captures]
trade_id: jsonpath "$.id"

POST {{base_url}}/api/v1/trades
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
Idempotency-Key: {{newUuid}}
{"name": "Edit Plant"}
HTTP 201

# A rename raises the version.
PATCH {{base_url}}/api/v1/trades/{{trade_id}}
x-tenant-id: {{own}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 1, "name": "  Edit Civil works "}
HTTP 200
[Asserts]
jsonpath "$.name" == "Edit Civil works"
jsonpath "$.record_version" == 2

# A rename that changes nothing answers 200 and leaves the version where it was.
PATCH {{base_url}}/api/v1/trades/{{trade_id}}
x-tenant-id: {{own}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 2, "name": "Edit Civil works"}
HTTP 200
[Asserts]
jsonpath "$.record_version" == 2

# A stale version is refused with the current one, and changes nothing.
PATCH {{base_url}}/api/v1/trades/{{trade_id}}
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
{"record_version": 1, "name": "Edit Stale"}
HTTP 409
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "OPTIMISTIC_LOCK_CONFLICT"
jsonpath "$.current_record_version" == 2

# A name another trade holds is refused, ignoring case.
PATCH {{base_url}}/api/v1/trades/{{trade_id}}
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
{"record_version": 2, "name": "EDIT PLANT"}
HTTP 409
[Asserts]
jsonpath "$.errorCode" == "TRADE_NAME_TAKEN"

# A body without a version or a name, and one with a version below 1, answer 400.
PATCH {{base_url}}/api/v1/trades/{{trade_id}}
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
{"name": "No version"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
body contains "record_version"

PATCH {{base_url}}/api/v1/trades/{{trade_id}}
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
{"record_version": 2}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
body contains "name"

PATCH {{base_url}}/api/v1/trades/{{trade_id}}
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
{"record_version": 0, "name": "Zero"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

# An id that is not a UUID answers 400, and one of no trade, and one of another tenant, answer 404.
PATCH {{base_url}}/api/v1/trades/not-a-uuid
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
{"record_version": 1, "name": "Nowhere"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

PATCH {{base_url}}/api/v1/trades/{{newUuid}}
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
{"record_version": 1, "name": "Nowhere"}
HTTP 404
[Asserts]
jsonpath "$.errorCode" == "TRADE_NOT_FOUND"

PATCH {{base_url}}/api/v1/trades/{{trade_id}}
x-tenant-id: {{other_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
{"record_version": 2, "name": "Taken over"}
HTTP 404
[Asserts]
jsonpath "$.errorCode" == "TRADE_NOT_FOUND"

# A trade that is not retired cannot be returned.
POST {{base_url}}/api/v1/trades/{{trade_id}}/restore
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
{"record_version": 2}
HTTP 409
[Asserts]
jsonpath "$.errorCode" == "TRADE_NOT_RETIRED"

# A stale version is checked before the state.
POST {{base_url}}/api/v1/trades/{{trade_id}}/restore
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
{"record_version": 1}
HTTP 409
[Asserts]
jsonpath "$.errorCode" == "OPTIMISTIC_LOCK_CONFLICT"
jsonpath "$.current_record_version" == 2

# A retirement stamps the trade.
POST {{base_url}}/api/v1/trades/{{trade_id}}/retire
x-tenant-id: {{own}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 2}
HTTP 200
[Asserts]
jsonpath "$.retired_at" isString
jsonpath "$.record_version" == 3

# A retired trade cannot be retired again.
POST {{base_url}}/api/v1/trades/{{trade_id}}/retire
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
{"record_version": 3}
HTTP 409
[Asserts]
jsonpath "$.errorCode" == "TRADE_RETIRED"

# A retired trade is renamed, and stays retired.
PATCH {{base_url}}/api/v1/trades/{{trade_id}}
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
{"record_version": 3, "name": "Edit Civil old"}
HTTP 200
[Asserts]
jsonpath "$.name" == "Edit Civil old"
jsonpath "$.retired_at" isString
jsonpath "$.record_version" == 4

# A retired trade keeps its name against a new trade.
POST {{base_url}}/api/v1/trades
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
Idempotency-Key: {{newUuid}}
{"name": "edit civil old"}
HTTP 409
[Asserts]
jsonpath "$.errorCode" == "TRADE_NAME_TAKEN"

# A return clears the retirement.
POST {{base_url}}/api/v1/trades/{{trade_id}}/restore
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
{"record_version": 4}
HTTP 200
[Asserts]
jsonpath "$.retired_at" == null
jsonpath "$.record_version" == 5

# A retire or a return without a version, and of an unknown trade, are refused.
POST {{base_url}}/api/v1/trades/{{trade_id}}/retire
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
{}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

POST {{base_url}}/api/v1/trades/{{newUuid}}/retire
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
{"record_version": 1}
HTTP 404
[Asserts]
jsonpath "$.errorCode" == "TRADE_NOT_FOUND"

POST {{base_url}}/api/v1/trades/{{newUuid}}/restore
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
{"record_version": 1}
HTTP 404
[Asserts]
jsonpath "$.errorCode" == "TRADE_NOT_FOUND"
