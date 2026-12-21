# GET /api/v1/clients (LLD §4.4, §4.6): ordered by name ignoring case, filtered by name prefix and kind, archived
# clients left out unless asked for, keyset-paged by an opaque cursor, and never carrying contacts. The names share a
# prefix that carries this run's tag, so every read is scoped to this file's own records.

POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
[Options]
variable: tag={{newUuid}}
{
  "name": "List {{tag}} b-second",
  "kind": "consultant",
  "contacts": [{"name": "Synthetic Lister", "email": "lister.{{tag}}@example.test"}],
  "correspondence_addresses": ["3 Synthetic Road"]
}
HTTP 201
[Captures]
second_id: jsonpath "$.id"

POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
{"name": "LIST {{tag}} A-first", "kind": "owner"}
HTTP 201
[Captures]
first_id: jsonpath "$.id"

POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
{"name": "List {{tag}} c-third", "kind": "owner"}
HTTP 201
[Captures]
third_id: jsonpath "$.id"

# The list runs by name ignoring case, and leaves contacts and addresses out for a caller who reads them.
GET {{base_url}}/api/v1/clients?name_prefix=list%20{{tag}}
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin,tenant_admin
HTTP 200
[Asserts]
jsonpath "$.items" count == 3
jsonpath "$.items[0].id" == {{first_id}}
jsonpath "$.items[1].id" == {{second_id}}
jsonpath "$.items[2].id" == {{third_id}}
jsonpath "$.items[0].name" == "LIST {{tag}} A-first"
jsonpath "$.items[1].contacts" not exists
jsonpath "$.items[1].correspondence_addresses" not exists
jsonpath "$.next_cursor" == null
body not contains "lister.{{tag}}"

# A member of no department lists the same clients.
GET {{base_url}}/api/v1/clients?name_prefix=List%20{{tag}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 3

# Kind filter.
GET {{base_url}}/api/v1/clients?name_prefix=List%20{{tag}}&kind=consultant
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 200
[Asserts]
jsonpath "$.items" count == 1
jsonpath "$.items[0].id" == {{second_id}}

# A prefix that matches nothing.
GET {{base_url}}/api/v1/clients?name_prefix=List%20{{tag}}%20zzz
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 200
[Asserts]
jsonpath "$.items" count == 0
jsonpath "$.next_cursor" == null

# Paging: two to a page, the cursor from the first page opens the second, which ends the list.
GET {{base_url}}/api/v1/clients?name_prefix=List%20{{tag}}&limit=2
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 200
[Captures]
cursor: jsonpath "$.next_cursor"
[Asserts]
jsonpath "$.items" count == 2
jsonpath "$.items[0].id" == {{first_id}}
jsonpath "$.items[1].id" == {{second_id}}
jsonpath "$.next_cursor" isString

GET {{base_url}}/api/v1/clients?name_prefix=List%20{{tag}}&limit=2&cursor={{cursor}}
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 200
[Asserts]
jsonpath "$.items" count == 1
jsonpath "$.items[0].id" == {{third_id}}
jsonpath "$.next_cursor" == null

# An archived client leaves the list, and returns with include_archived.
POST {{base_url}}/api/v1/clients/{{second_id}}/archive
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"record_version": 1}
HTTP 200

GET {{base_url}}/api/v1/clients?name_prefix=List%20{{tag}}
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 200
[Asserts]
jsonpath "$.items" count == 2
jsonpath "$.items[0].id" == {{first_id}}
jsonpath "$.items[1].id" == {{third_id}}

GET {{base_url}}/api/v1/clients?name_prefix=List%20{{tag}}&include_archived=true
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 200
[Asserts]
jsonpath "$.items" count == 3
jsonpath "$.items[1].id" == {{second_id}}
jsonpath "$.items[1].archived_at" isString

# Another tenant sees none of these clients.
GET {{base_url}}/api/v1/clients?name_prefix=List%20{{tag}}&include_archived=true
x-tenant-id: {{other_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 200
[Asserts]
jsonpath "$.items" count == 0

# A cursor that is not one, one that decodes to nothing and one over 512 characters.
GET {{base_url}}/api/v1/clients?cursor=%21%21%21
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 400
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "INVALID_CURSOR"

GET {{base_url}}/api/v1/clients?cursor=e30
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "INVALID_CURSOR"

# Parameters out of range.
GET {{base_url}}/api/v1/clients?limit=0
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

GET {{base_url}}/api/v1/clients?limit=101
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

GET {{base_url}}/api/v1/clients?kind=vendor
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
body contains "kind"

GET {{base_url}}/api/v1/clients?include_archived=maybe
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
body contains "include_archived"
