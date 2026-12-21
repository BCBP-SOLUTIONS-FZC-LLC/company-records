# DELETE /api/v1/internal/tenants/{tenant_id}/records (LLD §2.7, §9.2, contract §4.4): the Tender departure job deletes
# every record of a tenant that left. The first call closes the tenant, so a write is refused with 409 TENANT_CLOSED,
# and deletes in batches; a repeat answers 204 again. Another tenant's records stay. Only the departure principal is
# admitted. The file deletes its own tenant (departure_tenant).

POST {{base_url}}/api/v1/clients
x-tenant-id: {{departure_tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:preparator
Idempotency-Key: {{newUuid}}
[Options]
variable: tag={{newUuid}}
{
  "name": "Departure Client {{tag}}",
  "kind": "owner",
  "contacts": [{"name": "Synthetic Leaver", "email": "leaver.{{tag}}@example.test"}]
}
HTTP 201
[Captures]
client_id: jsonpath "$.id"

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{departure_tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:preparator
Idempotency-Key: {{newUuid}}
{"name": "Departure Vendor {{tag}}"}
HTTP 201
[Captures]
vendor_id: jsonpath "$.id"

POST {{base_url}}/api/v1/internal/tenants/{{departure_tenant}}/library/items
x-tenant-id: {{departure_tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_service}}
Idempotency-Key: {{newUuid}}
{
  "kind": "approved_answer",
  "title": "Departure Answer {{tag}}",
  "text": "Synthetic answer {{tag}}",
  "owning_department_id": "{{dept_bd}}",
  "valid_until": "2031-01-02",
  "source_content_version_id": "{{newUuid}}",
  "source_tender_id": "{{newUuid}}",
  "requested_by_user_id": "{{plain_user}}"
}
HTTP 201

POST {{base_url}}/api/v1/clients
x-tenant-id: {{other_tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:preparator
Idempotency-Key: {{newUuid}}
{"name": "Departure Other Tenant Client {{tag}}", "kind": "owner"}
HTTP 201
[Captures]
other_client_id: jsonpath "$.id"

GET {{base_url}}/api/v1/internal/tenants/{{departure_tenant}}/records
x-tenant-id: {{departure_tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_service}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 3

# The tenant's own Tender Service principal, a gateway caller and a user are refused, and nothing is deleted.
DELETE {{base_url}}/api/v1/internal/tenants/{{departure_tenant}}/records
x-tenant-id: {{departure_tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_service}}
HTTP 403
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "CALLER_NOT_ADMITTED"

DELETE {{base_url}}/api/v1/internal/tenants/{{departure_tenant}}/records
x-tenant-id: {{departure_tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_gateway}}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "CALLER_NOT_ADMITTED"

DELETE {{base_url}}/api/v1/internal/tenants/{{departure_tenant}}/records
x-tenant-id: {{departure_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tenant_admin
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "IDENTITY_MISSING"

DELETE {{base_url}}/api/v1/internal/tenants/{{other_tenant}}/records
x-tenant-id: {{departure_tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_departure}}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "TENANT_PATH_MISMATCH"

GET {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{departure_tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:preparator
HTTP 200

# The departure principal deletes the tenant's records: 204 with no body.
DELETE {{base_url}}/api/v1/internal/tenants/{{departure_tenant}}/records
x-tenant-id: {{departure_tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_departure}}
HTTP 204
[Asserts]
body == ""

# A repeat after completion answers 204 again.
DELETE {{base_url}}/api/v1/internal/tenants/{{departure_tenant}}/records
x-tenant-id: {{departure_tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_departure}}
HTTP 204

# Nothing is left, and the tenant refuses a write.
GET {{base_url}}/api/v1/internal/tenants/{{departure_tenant}}/records
x-tenant-id: {{departure_tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_service}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 0

GET {{base_url}}/api/v1/clients/{{client_id}}
x-tenant-id: {{departure_tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:preparator
HTTP 404
[Asserts]
jsonpath "$.errorCode" == "CLIENT_NOT_FOUND"

GET {{base_url}}/api/v1/vendors/{{vendor_id}}
x-tenant-id: {{departure_tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:preparator
HTTP 404

POST {{base_url}}/api/v1/clients
x-tenant-id: {{departure_tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:preparator
Idempotency-Key: {{newUuid}}
{"name": "Departure Late Client {{tag}}", "kind": "owner"}
HTTP 409
[Asserts]
jsonpath "$.errorCode" == "TENANT_CLOSED"

# Another tenant's record is unchanged.
GET {{base_url}}/api/v1/clients/{{other_client_id}}
x-tenant-id: {{other_tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:preparator
HTTP 200
[Asserts]
jsonpath "$.name" == "Departure Other Tenant Client {{tag}}"
