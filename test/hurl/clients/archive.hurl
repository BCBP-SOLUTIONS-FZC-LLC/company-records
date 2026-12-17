# POST /api/v1/clients/{client_id}/archive and /restore (LLD §4.3 item 5, §4.6): each moves record_version on by one,
# archiving twice and restoring a client that is not archived are refused, and a stale version changes nothing. An
# archived client keeps its name, so no other client takes it.

POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
[Options]
variable: tag={{newUuid}}
{"name": "Archive {{tag}}", "kind": "owner", "contacts": [{"name": "Synthetic Keeper", "email": "keeper.{{tag}}@example.test"}]}
HTTP 201
[Captures]
client_id: jsonpath "$.id"

# Restoring a client that is not archived.
POST {{base_url}}/api/v1/clients/{{client_id}}/restore
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"record_version": 1}
HTTP 409
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "RECORD_NOT_ARCHIVED"

# A stale version is refused before the client changes.
POST {{base_url}}/api/v1/clients/{{client_id}}/archive
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"record_version": 7}
HTTP 409
[Asserts]
jsonpath "$.errorCode" == "OPTIMISTIC_LOCK_CONFLICT"

# A Tender/BD user archives it; the contacts stay with the record.
POST {{base_url}}/api/v1/clients/{{client_id}}/archive
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:preparator
{"record_version": 1}
HTTP 200
[Asserts]
jsonpath "$.id" == {{client_id}}
jsonpath "$.archived_at" isString
jsonpath "$.record_version" == 2
jsonpath "$.contacts[0].email" == "keeper.{{tag}}@example.test"

# Archiving twice.
POST {{base_url}}/api/v1/clients/{{client_id}}/archive
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"record_version": 2}
HTTP 409
[Asserts]
jsonpath "$.errorCode" == "RECORD_ALREADY_ARCHIVED"

# An archived client is still read by id, and keeps its name.
GET {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 200
[Asserts]
jsonpath "$.archived_at" isString

POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
{"name": "archive {{tag}}", "kind": "owner"}
HTTP 409
[Asserts]
jsonpath "$.errorCode" == "CLIENT_NAME_TAKEN"

# A stale version on a restore.
POST {{base_url}}/api/v1/clients/{{client_id}}/restore
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"record_version": 1}
HTTP 409
[Asserts]
jsonpath "$.errorCode" == "OPTIMISTIC_LOCK_CONFLICT"

# A Tender Admin restores it.
POST {{base_url}}/api/v1/clients/{{client_id}}/restore
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"record_version": 2}
HTTP 200
[Asserts]
jsonpath "$.id" == {{client_id}}
jsonpath "$.archived_at" == null
jsonpath "$.record_version" == 3

# Restored once more is a client that is not archived.
POST {{base_url}}/api/v1/clients/{{client_id}}/restore
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"record_version": 3}
HTTP 409
[Asserts]
jsonpath "$.errorCode" == "RECORD_NOT_ARCHIVED"

# A body that is missing the version, or has one under 1, or carries another field.
POST {{base_url}}/api/v1/clients/{{client_id}}/archive
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
body contains "record_version"

POST {{base_url}}/api/v1/clients/{{client_id}}/restore
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"record_version": 0}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

POST {{base_url}}/api/v1/clients/{{client_id}}/archive
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"record_version": 3, "name": "x"}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

# An id no client has, another tenant's client, and a path that is no UUID, on both routes.
POST {{base_url}}/api/v1/clients/{{newUuid}}/archive
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"record_version": 1}
HTTP 404
[Asserts]
jsonpath "$.errorCode" == "CLIENT_NOT_FOUND"

POST {{base_url}}/api/v1/clients/{{newUuid}}/restore
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"record_version": 1}
HTTP 404
[Asserts]
jsonpath "$.errorCode" == "CLIENT_NOT_FOUND"

POST {{base_url}}/api/v1/clients/{{client_id}}/archive
x-tenant-id: {{other_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"record_version": 3}
HTTP 404
[Asserts]
jsonpath "$.errorCode" == "CLIENT_NOT_FOUND"

POST {{base_url}}/api/v1/clients/{{client_id}}/restore
x-tenant-id: {{other_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"record_version": 3}
HTTP 404
[Asserts]
jsonpath "$.errorCode" == "CLIENT_NOT_FOUND"

POST {{base_url}}/api/v1/clients/not-a-uuid/archive
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"record_version": 1}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

POST {{base_url}}/api/v1/clients/not-a-uuid/restore
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"record_version": 1}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
