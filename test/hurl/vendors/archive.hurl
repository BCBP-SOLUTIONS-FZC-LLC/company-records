# POST /api/v1/vendors/{vendor_id}/archive and /restore (LLD §4.7): each moves record_version on by one, archiving
# twice and restoring a vendor that is not archived are refused, a stale version is refused first, and an archived
# vendor keeps its name and can still be edited.

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
[Options]
variable: tag={{newUuid}}
{"name": "Archive {{tag}}", "contacts": [{"name": "Synthetic Keeper", "email": "keeper.{{tag}}@example.test"}]}
HTTP 201
[Captures]
vendor_id: jsonpath "$.id"

# Restoring a vendor that is not archived.
POST {{base_url}}/api/v1/vendors/{{vendor_id}}/restore
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 1}
HTTP 409
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "RECORD_NOT_ARCHIVED"

# A stale version is checked before the state.
POST {{base_url}}/api/v1/vendors/{{vendor_id}}/archive
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 7}
HTTP 409
[Asserts]
jsonpath "$.errorCode" == "OPTIMISTIC_LOCK_CONFLICT"
jsonpath "$.current_record_version" == 1

# A Procurement user archives it; the contacts stay with the record.
POST {{base_url}}/api/v1/vendors/{{vendor_id}}/archive
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:preparator
{"record_version": 1}
HTTP 200
[Asserts]
jsonpath "$.archived_at" isString
jsonpath "$.record_version" == 2
jsonpath "$.contacts[0].email" == "keeper.{{tag}}@example.test"

POST {{base_url}}/api/v1/vendors/{{vendor_id}}/archive
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 2}
HTTP 409
[Asserts]
jsonpath "$.errorCode" == "RECORD_ALREADY_ARCHIVED"

# An archived vendor is still read by id, keeps its name against a new vendor, and can still be edited.
GET {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
HTTP 200
[Asserts]
jsonpath "$.archived_at" isString

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
Idempotency-Key: {{newUuid}}
{"name": "archive {{tag}}"}
HTTP 409
[Asserts]
jsonpath "$.errorCode" == "VENDOR_NAME_TAKEN"

PATCH {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 2, "notes": "Edited while archived"}
HTTP 200
[Asserts]
jsonpath "$.archived_at" isString
jsonpath "$.record_version" == 3

# A restore clears the archive.
POST {{base_url}}/api/v1/vendors/{{vendor_id}}/restore
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 3}
HTTP 200
[Asserts]
jsonpath "$.archived_at" == null
jsonpath "$.record_version" == 4

POST {{base_url}}/api/v1/vendors/{{vendor_id}}/restore
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 4}
HTTP 409
[Asserts]
jsonpath "$.errorCode" == "RECORD_NOT_ARCHIVED"

# A body without a version, a vendor that does not exist, an id that is none and another tenant's vendor are refused.
POST {{base_url}}/api/v1/vendors/{{vendor_id}}/archive
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

POST {{base_url}}/api/v1/vendors/{{newUuid}}/archive
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 1}
HTTP 404
[Asserts]
jsonpath "$.errorCode" == "VENDOR_NOT_FOUND"

POST {{base_url}}/api/v1/vendors/{{newUuid}}/restore
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 1}
HTTP 404
[Asserts]
jsonpath "$.errorCode" == "VENDOR_NOT_FOUND"

POST {{base_url}}/api/v1/vendors/not-a-uuid/archive
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 1}
HTTP 400
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

POST {{base_url}}/api/v1/vendors/{{vendor_id}}/archive
x-tenant-id: {{other_tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:approver
{"record_version": 4}
HTTP 404
[Asserts]
jsonpath "$.errorCode" == "VENDOR_NOT_FOUND"
