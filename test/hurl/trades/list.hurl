# GET /api/v1/trades (LLD §4.4, §4.7): ordered by name ignoring case, retired trades left out unless asked for,
# keyset-paged by an opaque cursor, read by any member. The file runs in a tenant of its own, so the list holds only
# its trades.

POST {{base_url}}/api/v1/trades
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
Idempotency-Key: {{newUuid}}
[Options]
variable: own={{newUuid}}
{"name": "b-second"}
HTTP 201
[Captures]
second_id: jsonpath "$.id"

POST {{base_url}}/api/v1/trades
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
Idempotency-Key: {{newUuid}}
{"name": "A-first"}
HTTP 201
[Captures]
first_id: jsonpath "$.id"

POST {{base_url}}/api/v1/trades
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
Idempotency-Key: {{newUuid}}
{"name": "c-third"}
HTTP 201
[Captures]
third_id: jsonpath "$.id"

# Any member reads the list, in name order ignoring case.
GET {{base_url}}/api/v1/trades
x-tenant-id: {{own}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 3
jsonpath "$.items[0].id" == {{first_id}}
jsonpath "$.items[1].id" == {{second_id}}
jsonpath "$.items[2].id" == {{third_id}}
jsonpath "$.next_cursor" == null

# Paging: two to a page, the cursor from the first page opens the second, which ends the list.
GET {{base_url}}/api/v1/trades?limit=2
x-tenant-id: {{own}}
x-user-id: {{plain_user}}
HTTP 200
[Captures]
cursor: jsonpath "$.next_cursor"
[Asserts]
jsonpath "$.items" count == 2
jsonpath "$.next_cursor" isString

GET {{base_url}}/api/v1/trades?limit=2&cursor={{cursor}}
x-tenant-id: {{own}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 1
jsonpath "$.items[0].id" == {{third_id}}
jsonpath "$.next_cursor" == null

# A retired trade leaves the list, and returns with include_retired.
POST {{base_url}}/api/v1/trades/{{second_id}}/retire
x-tenant-id: {{own}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
{"record_version": 1}
HTTP 200

GET {{base_url}}/api/v1/trades
x-tenant-id: {{own}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 2

GET {{base_url}}/api/v1/trades?include_retired=true
x-tenant-id: {{own}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 3
jsonpath "$.items[1].id" == {{second_id}}
jsonpath "$.items[1].retired_at" isString

# Another tenant sees none of these trades.
GET {{base_url}}/api/v1/trades?include_retired=true
x-tenant-id: {{other_tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
body not contains "{{first_id}}"

# A limit of 0 or 101, a flag that is no boolean, and a cursor that is none, are refused.
GET {{base_url}}/api/v1/trades?limit=0
x-tenant-id: {{own}}
x-user-id: {{plain_user}}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

GET {{base_url}}/api/v1/trades?limit=101
x-tenant-id: {{own}}
x-user-id: {{plain_user}}
HTTP 400

GET {{base_url}}/api/v1/trades?include_retired=yes
x-tenant-id: {{own}}
x-user-id: {{plain_user}}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

GET {{base_url}}/api/v1/trades?cursor=%21%21%21
x-tenant-id: {{own}}
x-user-id: {{plain_user}}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "INVALID_CURSOR"
