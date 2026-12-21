# POST /api/v1/internal/tenants/{tenant_id}/library/items (LLD §4.10, contract §4.1): the Tender Service promotes an
# approved answer. A new source content version makes an item (201), a repeat of it finds the item (200) and the first
# title stands, a repeat of the key answers the stored outcome and marks the replay, and a body that breaks the schema is refused with 422. Only the
# Tender Service principal is admitted, and only with the system identity. Every title carries this run's tag, and the
# source content versions are this file's own.

POST {{base_url}}/api/v1/internal/tenants/{{tenant}}/library/items
x-tenant-id: {{tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_service}}
Idempotency-Key: {{key_one}}
[Options]
variable: tag={{newUuid}}
variable: source_version={{newUuid}}
variable: source_tender={{newUuid}}
variable: dept={{dept_promotion}}
variable: requester={{newUuid}}
variable: key_one={{newUuid}}
{
  "kind": "approved_answer",
  "title": "  Promoted One {{tag}} ",
  "text": "Synthetic answer {{tag}}",
  "owning_department_id": "{{dept}}",
  "valid_until": "2031-01-02",
  "source_content_version_id": "{{source_version}}",
  "source_tender_id": "{{source_tender}}",
  "requested_by_user_id": "{{requester}}"
}
HTTP 201
[Asserts]
header "Content-Type" startsWith "application/json"
header "Idempotent-Replayed" not exists
jsonpath "$.version_no" == 1
jsonpath "$.item_id" matches /^[0-9a-f-]{36}$/
[Captures]
item_id: jsonpath "$.item_id"
version_id: jsonpath "$.version_id"

# The item is an approved answer of the source, with the title trimmed and the answer sealed.
GET {{base_url}}/api/v1/library/items/{{item_id}}
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 200
[Asserts]
jsonpath "$.kind" == "approved_answer"
jsonpath "$.owning_department_id" == "{{dept}}"
jsonpath "$.source_content_version_id" == "{{source_version}}"
jsonpath "$.source_tender_id" == "{{source_tender}}"
jsonpath "$.version.id" == "{{version_id}}"
jsonpath "$.version.version_no" == 1
jsonpath "$.version.title" == "Promoted One {{tag}}"
jsonpath "$.version.answer_text" == "Synthetic answer {{tag}}"
jsonpath "$.version.valid_until" == "2031-01-02"
jsonpath "$.version.recorded_by_subject_id" == "{{requester}}"

# The same source with another key finds the item, and its first title stands.
POST {{base_url}}/api/v1/internal/tenants/{{tenant}}/library/items
x-tenant-id: {{tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_service}}
Idempotency-Key: {{key_two}}
[Options]
variable: key_two={{newUuid}}
{
  "kind": "approved_answer",
  "title": "Promoted Again {{tag}}",
  "text": "Another answer",
  "owning_department_id": "{{dept}}",
  "review_by": "2030-12-31",
  "source_content_version_id": "{{source_version}}",
  "source_tender_id": "{{source_tender}}",
  "requested_by_user_id": "{{requester}}"
}
HTTP 200
[Asserts]
jsonpath "$.item_id" == "{{item_id}}"
jsonpath "$.version_id" == "{{version_id}}"
jsonpath "$.version_no" == 1

GET {{base_url}}/api/v1/library/items/{{item_id}}
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
HTTP 200
[Asserts]
jsonpath "$.version.title" == "Promoted One {{tag}}"
jsonpath "$.version.version_no" == 1

# A repeat of the first key answers the stored outcome, 201 of the creation, and is marked as a replay.
POST {{base_url}}/api/v1/internal/tenants/{{tenant}}/library/items
x-tenant-id: {{tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_service}}
Idempotency-Key: {{key_one}}
{
  "kind": "approved_answer",
  "title": "  Promoted One {{tag}} ",
  "text": "Synthetic answer {{tag}}",
  "owning_department_id": "{{dept}}",
  "valid_until": "2031-01-02",
  "source_content_version_id": "{{source_version}}",
  "source_tender_id": "{{source_tender}}",
  "requested_by_user_id": "{{requester}}"
}
HTTP 201
[Asserts]
header "Idempotent-Replayed" == "true"
jsonpath "$.item_id" == "{{item_id}}"
jsonpath "$.version_id" == "{{version_id}}"

# The first key with another body is refused.
POST {{base_url}}/api/v1/internal/tenants/{{tenant}}/library/items
x-tenant-id: {{tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_service}}
Idempotency-Key: {{key_one}}
{
  "kind": "approved_answer",
  "title": "A different title {{tag}}",
  "text": "Synthetic answer {{tag}}",
  "owning_department_id": "{{dept}}",
  "valid_until": "2031-01-02",
  "source_content_version_id": "{{source_version}}",
  "source_tender_id": "{{source_tender}}",
  "requested_by_user_id": "{{requester}}"
}
HTTP 422
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "IDEMPOTENCY_KEY_REUSED"

# A body that breaks the LibraryPromotionCreate schema is refused with 422, and nothing is written.
POST {{base_url}}/api/v1/internal/tenants/{{tenant}}/library/items
x-tenant-id: {{tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_service}}
Idempotency-Key: {{newUuid}}
{
  "kind": "policy",
  "title": "Promoted Wrong Kind {{tag}}",
  "text": "Synthetic answer",
  "owning_department_id": "{{dept}}",
  "valid_until": "2031-01-02",
  "source_content_version_id": "{{newUuid}}",
  "source_tender_id": "{{source_tender}}",
  "requested_by_user_id": "{{requester}}"
}
HTTP 422
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "VALIDATION_FAILED"
jsonpath "$.validationErrors[0].field" == "kind"

POST {{base_url}}/api/v1/internal/tenants/{{tenant}}/library/items
x-tenant-id: {{tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_service}}
Idempotency-Key: {{newUuid}}
{
  "kind": "approved_answer",
  "text": "Synthetic answer",
  "owning_department_id": "{{dept}}",
  "valid_until": "2031-01-02",
  "source_content_version_id": "{{newUuid}}",
  "source_tender_id": "{{source_tender}}",
  "requested_by_user_id": "{{requester}}"
}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
jsonpath "$.validationErrors[0].field" == "title"

POST {{base_url}}/api/v1/internal/tenants/{{tenant}}/library/items
x-tenant-id: {{tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_service}}
Idempotency-Key: {{newUuid}}
{
  "kind": "approved_answer",
  "title": "Promoted Bad Date {{tag}}",
  "text": "Synthetic answer",
  "owning_department_id": "{{dept}}",
  "valid_until": "soon",
  "source_content_version_id": "{{newUuid}}",
  "source_tender_id": "{{source_tender}}",
  "requested_by_user_id": "{{requester}}"
}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"
jsonpath "$.validationErrors[0].field" == "valid_until"

POST {{base_url}}/api/v1/internal/tenants/{{tenant}}/library/items
x-tenant-id: {{tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_service}}
Idempotency-Key: {{newUuid}}
{
  "kind": "approved_answer",
  "title": "Promoted No Validity {{tag}}",
  "text": "Synthetic answer",
  "owning_department_id": "{{dept}}",
  "source_content_version_id": "{{newUuid}}",
  "source_tender_id": "{{source_tender}}",
  "requested_by_user_id": "{{requester}}"
}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "LIBRARY_VALIDITY_REQUIRED"

POST {{base_url}}/api/v1/internal/tenants/{{tenant}}/library/items
x-tenant-id: {{tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_service}}
{
  "kind": "approved_answer",
  "title": "Promoted No Key {{tag}}",
  "text": "Synthetic answer",
  "owning_department_id": "{{dept}}",
  "valid_until": "2031-01-02",
  "source_content_version_id": "{{newUuid}}",
  "source_tender_id": "{{source_tender}}",
  "requested_by_user_id": "{{requester}}"
}
HTTP 422
[Asserts]
jsonpath "$.errorCode" == "VALIDATION_FAILED"

# Only the Tender Service principal is admitted: the departure principal, a gateway caller and a user are refused.
POST {{base_url}}/api/v1/internal/tenants/{{tenant}}/library/items
x-tenant-id: {{tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_departure}}
Idempotency-Key: {{newUuid}}
{
  "kind": "approved_answer",
  "title": "Promoted Departure {{tag}}",
  "text": "Synthetic answer",
  "owning_department_id": "{{dept}}",
  "valid_until": "2031-01-02",
  "source_content_version_id": "{{newUuid}}",
  "source_tender_id": "{{source_tender}}",
  "requested_by_user_id": "{{requester}}"
}
HTTP 403
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "CALLER_NOT_ADMITTED"

POST {{base_url}}/api/v1/internal/tenants/{{tenant}}/library/items
x-tenant-id: {{tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_gateway}}
Idempotency-Key: {{newUuid}}
{
  "kind": "approved_answer",
  "title": "Promoted Gateway {{tag}}",
  "text": "Synthetic answer",
  "owning_department_id": "{{dept}}",
  "valid_until": "2031-01-02",
  "source_content_version_id": "{{newUuid}}",
  "source_tender_id": "{{source_tender}}",
  "requested_by_user_id": "{{requester}}"
}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "CALLER_NOT_ADMITTED"

POST {{base_url}}/api/v1/internal/tenants/{{tenant}}/library/items
x-tenant-id: {{tenant}}
x-user-id: {{admin_user}}
x-tenant-roles: tender_admin
Idempotency-Key: {{newUuid}}
{
  "kind": "approved_answer",
  "title": "Promoted User {{tag}}",
  "text": "Synthetic answer",
  "owning_department_id": "{{dept}}",
  "valid_until": "2031-01-02",
  "source_content_version_id": "{{newUuid}}",
  "source_tender_id": "{{source_tender}}",
  "requested_by_user_id": "{{requester}}"
}
HTTP 401
[Asserts]
jsonpath "$.errorCode" == "IDENTITY_MISSING"

# The tenant of the path is the tenant of the identity.
POST {{base_url}}/api/v1/internal/tenants/{{other_tenant}}/library/items
x-tenant-id: {{tenant}}
x-user-id: iam-system
x-tenant-roles: iam-system
x-forwarded-client-cert: {{xfcc_tender_service}}
Idempotency-Key: {{newUuid}}
{
  "kind": "approved_answer",
  "title": "Promoted Other Tenant {{tag}}",
  "text": "Synthetic answer",
  "owning_department_id": "{{dept}}",
  "valid_until": "2031-01-02",
  "source_content_version_id": "{{newUuid}}",
  "source_tender_id": "{{source_tender}}",
  "requested_by_user_id": "{{requester}}"
}
HTTP 403
[Asserts]
jsonpath "$.errorCode" == "TENANT_PATH_MISMATCH"
