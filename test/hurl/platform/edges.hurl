# The edges every deployment has before and beside the records routes: the probes, the metrics port, a request that
# carries no identity and a route nobody serves. {{no_identity_status}} is set by run.sh: 404 until the route is built,
# 401 after.

# Liveness checks no dependency.
GET {{base_url}}/healthz
HTTP 200
[Asserts]
jsonpath "$.status" == "ok"

# Readiness answers on the database and reports the peers beside it.
GET {{base_url}}/readyz
HTTP 200
[Asserts]
jsonpath "$.status" == "ready"
jsonpath "$.checks.database" == "ok"
jsonpath "$.info.openbao" == "ok"
jsonpath "$.info.catalog" == "ok"
jsonpath "$.info.tender" == "ok"

# The metrics port serves the scrape.
GET {{metrics_url}}/metrics
HTTP 200
[Asserts]
body contains "go_gc_duration_seconds"

# A request with no identity header is refused as a problem document, whichever layer answers it.
GET {{base_url}}/api/v1/clients
HTTP *
[Asserts]
status == {{no_identity_status}}
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" isString

# A mesh route without the system-caller headers is refused the same way.
GET {{base_url}}/api/v1/internal/tenants/{{tenant}}/records
HTTP *
[Asserts]
status >= 400
status < 500
header "Content-Type" startsWith "application/problem+json"

# A route nobody serves.
GET {{base_url}}/nothing-here
HTTP 404
[Asserts]
header "Content-Type" startsWith "application/problem+json"
jsonpath "$.errorCode" == "ROUTE_NOT_FOUND"

# A method a probe does not take.
POST {{base_url}}/healthz
HTTP 405
[Asserts]
header "Allow" contains "GET"
