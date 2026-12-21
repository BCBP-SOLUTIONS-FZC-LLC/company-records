# POST /api/v1/internal/tenants/{tenant_id}/clients:match (LLD §4.10, contract §4.2): the Tender Service asks which active
# clients of a tenant have a contact with an address. The match is exact and ignores case, skips archived clients and
# vendors, lists at most 2 clients, and answers an empty list for no match. An address that is no email address is
# refused with 422, and only the Tender Service principal is admitted. Every address carries this run's tag, so the
# file owns its records.

POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:preparator
Idempotency-Key: {{newUuid}}
[Options]
variable: tag={{newUuid}}
{
  "name": "Match Client One {{tag}}",
  "kind": "owner",
  "contacts": [
    {"name": "Synthetic Solo", "email": "solo.{{tag}}@example.test"},
    {"name": "Synthetic Shared", "email": "Shared.{{tag}}@Example.Test"}
  ]
}
HTTP 201
[Captures]
client_one: jsonpath "$.id"

POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:preparator
Idempotency-Key: {{newUuid}}
{
  "name": "Match Client Two {{tag}}",
  "kind": "owner",
  "contacts": [{"name": "Synthetic Shared Two", "email": "shared.{{tag}}@example.test"}]
}
HTTP 201

POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:preparator
Idempotency-Key: {{newUuid}}
{
  "name": "Match Client Three {{tag}}",
  "kind": "owner",
  "contacts": [{"name": "Synthetic Shared Three", "email": "shared.{{tag}}@example.test"}]
}
HTTP 201

POST {{base_url}}/api/v1/clients
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:preparator
Idempotency-Key: {{newUuid}}
{
  "name": "Match Archived Client {{tag}}",
  "kind": "owner",
  "contacts": [{"name": "Synthetic Gone", "email": "gone.{{tag}}@example.test"}]
}
HTTP 201
[Captures]
archived_client: jsonpath "$.id"

POST {{base_url}}/api/v1/clients/{{archived_client}}/archive
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"record_version": 1}
HTTP 200

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:preparator
Idempotency-Key: {{newUuid}}
{
  "name": "Match Vendor {{tag}}",
  "contacts": [{"name": "Synthetic Vendor", "email": "vendor.{{tag}}@example.test"}]
}
HTTP 201

# An address held by one active client lists that client.
POST {{base_url}}/api/v1/internal/tenants/{{tenant}}/clients:match
x-tenant-id: {{tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_service}}
{"address": "solo.{{tag}}@example.test"}
HTTP 200
[Asserts]
header "Content-Type" startsWith "application/json"
jsonpath "$.client_ids" count == 1
jsonpath "$.client_ids[0]" == "{{client_one}}"

# The match ignores case.
POST {{base_url}}/api/v1/internal/tenants/{{tenant}}/clients:match
x-tenant-id: {{tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_service}}
{"address": "SOLO.{{tag}}@EXAMPLE.TEST"}
HTTP 200
[Asserts]
jsonpath "$.client_ids" count == 1
jsonpath "$.client_ids[0]" == "{{client_one}}"

# An address held by three active clients lists two.
POST {{base_url}}/api/v1/internal/tenants/{{tenant}}/clients:match
x-tenant-id: {{tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_service}}
{"address": "shared.{{tag}}@example.test"}
HTTP 200
[Asserts]
jsonpath "$.client_ids" count == 2

# An archived client and a vendor are not listed, and no match is an empty list.
POST {{base_url}}/api/v1/internal/tenants/{{tenant}}/clients:match
x-tenant-id: {{tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_service}}
{"address": "gone.{{tag}}@example.test"}
HTTP 200
[Asserts]
jsonpath "$.client_ids" count == 0

POST {{base_url}}/api/v1/internal/tenants/{{tenant}}/clients:match
x-tenant-id: {{tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_service}}
{"address": "vendor.{{tag}}@example.test"}
HTTP 200
[Asserts]
jsonpath "$.client_ids" count == 0

POST {{base_url}}/api/v1/internal/tenants/{{tenant}}/clients:match
x-tenant-id: {{tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_service}}
{"address": "nobody.{{tag}}@example.test"}
HTTP 200
[Asserts]
jsonpath "$.client_ids" count == 0

# The address of another tenant's client is no match here.
POST {{base_url}}/api/v1/internal/tenants/{{other_tenant}}/clients:match
x-tenant-id: {{other_tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_service}}
{"address": "solo.{{tag}}@example.test"}
HTTP 200
[Asserts]
jsonpath "$.client_ids" count == 0

# An address that is no email address, a missing address and another field are refused with 422.
POST {{base_url}}/api/v1/internal/tenants/{{tenant}}/clients:match
x-tenant-id: {{tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_service}}
{"address": "not an address"}
HTTP 422
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "VALIDATION_FAILED"
jsonpath "$.validationErrors[0].field" == "address"

POST {{base_url}}/api/v1/internal/tenants/{{tenant}}/clients:match
x-tenant-id: {{tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_service}}
{}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
jsonpath "$.validationErrors[0].field" == "address"

POST {{base_url}}/api/v1/internal/tenants/{{tenant}}/clients:match
x-tenant-id: {{tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_service}}
{"address": "solo.{{tag}}@example.test", "name": "Solo"}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

# Only the Tender Service principal is admitted, with the system identity, for the tenant of the path.
POST {{base_url}}/api/v1/internal/tenants/{{tenant}}/clients:match
x-tenant-id: {{tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_departure}}
{"address": "solo.{{tag}}@example.test"}
HTTP 403
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "CALLER_NOT_ADMITTED"

POST {{base_url}}/api/v1/internal/tenants/{{tenant}}/clients:match
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"address": "solo.{{tag}}@example.test"}
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "IDENTITY_MISSING"

POST {{base_url}}/api/v1/internal/tenants/{{other_tenant}}/clients:match
x-tenant-id: {{tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_service}}
{"address": "solo.{{tag}}@example.test"}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "TENANT_PATH_MISMATCH"
