# Security Policy

## Supported versions

| Version | Supported |
| :--- | :--- |
| `main` (latest) | Yes |
| Older tags | No |

Only the latest commit on `main` receives security fixes before the first release.

## Reporting a vulnerability

Report a vulnerability privately through [GitHub Security Advisories](https://github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/security/advisories/new). Do not open a public issue.

Include:

- the vulnerability and the affected component: an HTTP route, the identity checks, a row-level security policy, the encryption of contacts, an outbox payload or the audit trail;
- steps to reproduce;
- the impact: tenant data leakage, a row-level security bypass, exposure of a contact, privilege escalation or denial of service;
- any suggested fix or workaround.

### Response timeline

| Step | Target |
| :--- | :--- |
| Acknowledgement | 48 hours |
| Severity assessment | 5 business days |
| Patch release, critical or high | 14 days |
| Public disclosure | After the patch ships |

## Sensitive areas

- **Row-level security.** Every tenant-scoped table forces row-level security on the setting `app.tenant_id` (LLD §6.1). The database library sets it transaction-local from the verified identity. A session-level setting would leak a tenant across pooled connections.
- **Identity headers.** The service trusts the gateway's identity headers only after its own checks (LLD §4.1). Internal routes under `/api/v1/internal` admit only the mesh principals each route names (LLD §6.3).
- **Fresh authentication.** The two privacy routes require a recent sign-in through `x-auth-time` (LLD §4.1).
- **Contacts and keys.** Contacts are encrypted under the tenant's erasure key and matched by keyed hash. A key destroyed for erasure must never return (LLD §6.2, §9.2).
- **Outbox payloads.** Event payloads cross tenant boundaries in shared infrastructure, so they carry only what LLD §5 lists.

## Dependency vulnerabilities

`govulncheck` (`make vuln-check`) and OWASP Dependency-Check run on every CI run, and Trivy scans the image. Report a vulnerable transitive dependency through the advisory process above.
