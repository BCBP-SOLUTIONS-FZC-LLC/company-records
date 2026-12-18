# GET /api/v1/internal/tenants/{tenant_id}/records (LLD §4.10, contract §4.3): the Tender Service reads the records of a
# tenant for its resynchronisation, clients, then vendors, then library versions, as event payloads with their type, at
# the current restore epoch. Archived records are included. An invalid cursor is 400 INVALID_CURSOR, and only the Tender
# Service principal is admitted. The file reads its own tenant (records_tenant), so the counts are exact.

POST {{base_url}}/api/v1/clients
x-tenant-id: {{records_tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_bd}}:preparator
Idempotency-Key: {{newUuid}}
[Options]
variable: tag={{newUuid}}
{"name": "Records Client {{tag}}", "kind": "owner", "sector": "energy"}
HTTP 201
[Captures]
client_id: jsonpath "$.id"

POST {{base_url}}/api/v1/vendors
x-tenant-id: {{records_tenant}}
x-user-id: {{plain_user}}
x-departments: {{dept_procurement}}:preparator
Idempotency-Key: {{newUuid}}
{"name": "Records Vendor {{tag}}"}
HTTP 201
[Captures]
vendor_id: jsonpath "$.id"

POST {{base_url}}/api/v1/internal/tenants/{{records_tenant}}/library/items
x-tenant-id: {{records_tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_service}}
Idempotency-Key: {{newUuid}}
{
  "kind": "approved_answer",
  "title": "Records Answer {{tag}}",
  "text": "Synthetic answer {{tag}}",
  "owning_department_id": "{{dept_bd}}",
  "valid_until": "2031-01-02",
  "source_content_version_id": "{{newUuid}}",
  "source_tender_id": "{{newUuid}}",
  "requested_by_user_id": "{{plain_user}}"
}
HTTP 201
[Captures]
item_id: jsonpath "$.item_id"
version_id: jsonpath "$.version_id"

# The three kinds come in order, each as its event payload with the type in front.
GET {{base_url}}/api/v1/internal/tenants/{{records_tenant}}/records
x-tenant-id: {{records_tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_service}}
HTTP 200
[Asserts]
header "Content-Type" startsWith "application/json"
jsonpath "$.items" count == 3
jsonpath "$.next_cursor" == null
jsonpath "$.restore_epoch" >= 1
jsonpath "$.items[0].type" == "CompanyClientChanged"
jsonpath "$.items[0].client_id" == "{{client_id}}"
jsonpath "$.items[0].name" == "Records Client {{tag}}"
jsonpath "$.items[0].kind" == "owner"
jsonpath "$.items[0].sector" == "energy"
jsonpath "$.items[0].record_version" == 1
jsonpath "$.items[0].restore_epoch" >= 1
jsonpath "$.items[0].archived_at" == null
jsonpath "$.items[1].type" == "CompanyVendorChanged"
jsonpath "$.items[1].vendor_id" == "{{vendor_id}}"
jsonpath "$.items[1].name" == "Records Vendor {{tag}}"
jsonpath "$.items[2].type" == "CompanyLibraryItemVersioned"
jsonpath "$.items[2].item_id" == "{{item_id}}"
jsonpath "$.items[2].version_id" == "{{version_id}}"
jsonpath "$.items[2].version_no" == 1
jsonpath "$.items[2].kind" == "approved_answer"
jsonpath "$.items[2].valid_until" == "2031-01-02"
jsonpath "$.items[2].retired" == false
[Captures]
epoch: jsonpath "$.restore_epoch"

# An archived client stays in the read, with its archive time.
POST {{base_url}}/api/v1/clients/{{client_id}}/archive
x-tenant-id: {{records_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
{"record_version": 1}
HTTP 200

GET {{base_url}}/api/v1/internal/tenants/{{records_tenant}}/records
x-tenant-id: {{records_tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_service}}
HTTP 200
[Asserts]
jsonpath "$.items" count == 3
jsonpath "$.items[0].type" == "CompanyClientChanged"
jsonpath "$.items[0].record_version" == 2
jsonpath "$.items[0].archived_at" != null
jsonpath "$.restore_epoch" == {{epoch}}

# The records of another tenant are not in the page.
GET {{base_url}}/api/v1/internal/tenants/{{other_tenant}}/records
x-tenant-id: {{other_tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_service}}
HTTP 200
[Asserts]
jsonpath "$.items[*].client_id" not contains "{{client_id}}"

# A cursor the service did not issue is refused.
GET {{base_url}}/api/v1/internal/tenants/{{records_tenant}}/records?cursor=not-a-cursor
x-tenant-id: {{records_tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_service}}
HTTP 400
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "INVALID_CURSOR"

# Only the Tender Service principal is admitted, with the system identity, for the tenant of the path.
GET {{base_url}}/api/v1/internal/tenants/{{records_tenant}}/records
x-tenant-id: {{records_tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_departure}}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "CALLER_NOT_ADMITTED"

GET {{base_url}}/api/v1/internal/tenants/{{records_tenant}}/records
x-tenant-id: {{records_tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "IDENTITY_MISSING"

GET {{base_url}}/api/v1/internal/tenants/{{other_tenant}}/records
x-tenant-id: {{records_tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_service}}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "TENANT_PATH_MISMATCH"
