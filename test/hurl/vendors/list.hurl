# GET /api/v1/vendors (LLD §4.4, §4.7): ordered by name ignoring case, filtered by name prefix, trade, client and
# approval status, archived vendors left out unless asked for, keyset-paged, and never carrying contacts or notes.
# The names share a prefix that carries this run's tag, so every read is scoped to this file's own records.

POST {{base_url}}/api/v1/trades
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
Idempotency-Key: {{newUuid}}
[Options]
variable: tag={{newUuid}}
{"name": "Vendor List Civil {{tag}}"}
HTTP 201
[Captures]
civil_id: jsonpath "$.id"

POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
{"name": "Vendor List Client {{tag}}", "kind": "owner"}
HTTP 201
[Captures]
client_id: jsonpath "$.id"

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
{
  "name": "List {{tag}} b-second",
  "trade_ids": ["{{civil_id}}"],
  "client_approvals": {"{{client_id}}": "approved"},
  "contacts": [{"name": "Synthetic Lister", "email": "lister.{{tag}}@example.test"}],
  "notes": "List note {{tag}}"
}
HTTP 201
[Captures]
second_id: jsonpath "$.id"

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
{"name": "LIST {{tag}} A-first", "client_approvals": {"{{client_id}}": "not_approved"}}
HTTP 201
[Captures]
first_id: jsonpath "$.id"

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
{"name": "List {{tag}} c-third"}
HTTP 201
[Captures]
third_id: jsonpath "$.id"

# The list runs by name ignoring case, and leaves contacts and notes out for a reader who sees them elsewhere.
GET {{base_url}}/api/v1/vendors?name_prefix=list%20{{tag}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
HTTP 200
[Asserts]
jsonpath "$.items" count == 3
jsonpath "$.items[0].id" == {{first_id}}
jsonpath "$.items[1].id" == {{second_id}}
jsonpath "$.items[2].id" == {{third_id}}
jsonpath "$.items[1].trades[0].name" == "Vendor List Civil {{tag}}"
jsonpath "$.items[1].trades[0].retired" == false
jsonpath "$.items[1].contacts" not exists
jsonpath "$.items[1].notes" not exists
jsonpath "$.next_cursor" == null
body not contains "lister.{{tag}}"

# A member of no department lists the same vendors.
GET {{base_url}}/api/v1/vendors?name_prefix=List%20{{tag}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 3

# Trade filter.
GET {{base_url}}/api/v1/vendors?name_prefix=List%20{{tag}}&trade_id={{civil_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 1
jsonpath "$.items[0].id" == {{second_id}}

# Client filter alone matches any status; with an approval it matches that status.
GET {{base_url}}/api/v1/vendors?name_prefix=List%20{{tag}}&client_id={{client_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 2

GET {{base_url}}/api/v1/vendors?name_prefix=List%20{{tag}}&client_id={{client_id}}&approval=approved
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 1
jsonpath "$.items[0].id" == {{second_id}}

GET {{base_url}}/api/v1/vendors?name_prefix=List%20{{tag}}&client_id={{client_id}}&approval=pending_prequalification
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 0

# A prefix that matches nothing, and one with a wildcard character that matches only itself.
GET {{base_url}}/api/v1/vendors?name_prefix=List%20{{tag}}%20zzz
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 0

GET {{base_url}}/api/v1/vendors?name_prefix=%25{{tag}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 0

# Paging: two to a page, the cursor from the first page opens the second, which ends the list.
GET {{base_url}}/api/v1/vendors?name_prefix=List%20{{tag}}&limit=2
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Captures]
cursor: jsonpath "$.next_cursor"
[Asserts]
jsonpath "$.items" count == 2
jsonpath "$.items[0].id" == {{first_id}}
jsonpath "$.items[1].id" == {{second_id}}
jsonpath "$.next_cursor" isString

GET {{base_url}}/api/v1/vendors?name_prefix=List%20{{tag}}&limit=2&cursor={{cursor}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 1
jsonpath "$.items[0].id" == {{third_id}}
jsonpath "$.next_cursor" == null

# An archived vendor leaves the list, and returns with include_archived.
POST {{base_url}}/api/v1/vendors/{{second_id}}/archive
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 1}
HTTP 200

GET {{base_url}}/api/v1/vendors?name_prefix=List%20{{tag}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 2
jsonpath "$.items[0].id" == {{first_id}}
jsonpath "$.items[1].id" == {{third_id}}

GET {{base_url}}/api/v1/vendors?name_prefix=List%20{{tag}}&include_archived=true
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 3
jsonpath "$.items[1].id" == {{second_id}}
jsonpath "$.items[1].archived_at" isString

# Another tenant sees none of these vendors.
GET {{base_url}}/api/v1/vendors?name_prefix=List%20{{tag}}&include_archived=true
x-tenant-id: {{other_tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 0

# An approval without a client, an unknown status, ids that are none, a limit out of range, a flag that is no boolean
# and cursors that are none are refused.
GET {{base_url}}/api/v1/vendors?approval=approved
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
body contains "approval"

GET {{base_url}}/api/v1/vendors?client_id={{client_id}}&approval=maybe
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

GET {{base_url}}/api/v1/vendors?trade_id=not-a-uuid
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 400
[Asserts]
body contains "trade_id"

GET {{base_url}}/api/v1/vendors?trade_id=0123456789abcdef0123456789abcdef
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 400
[Asserts]
body contains "trade_id"

GET {{base_url}}/api/v1/vendors?client_id=not-a-uuid
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 400
[Asserts]
body contains "client_id"

GET {{base_url}}/api/v1/vendors?limit=0
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 400

GET {{base_url}}/api/v1/vendors?limit=101
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 400

GET {{base_url}}/api/v1/vendors?include_archived=yes
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 400

GET {{base_url}}/api/v1/vendors?cursor=%21%21%21
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "INVALID_CURSOR"
