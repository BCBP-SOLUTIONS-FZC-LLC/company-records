# Changelog

All notable changes are listed here, newest first. Versions follow `VERSIONING.md`.

## Unreleased

### Added

- **Content library routes.** The list, create, read, version list, new version, retire and restore routes of `/api/v1/library/items`, and the expiry work list at `/api/v1/work-lists/library-expiry`. An approver of the owning department and a Tenant Admin write; everyone reads. Every change is a new immutable version, a stale `expected_version_no` answers `409 OPTIMISTIC_LOCK_CONFLICT` with the current number, and the summary and answer text are stored encrypted under the version id. Retire and restore re-seal the content under their new version, so they hold an idempotency lease. A standing qualification takes a shared lock on its client in the write transaction. Each version writes a `CompanyLibraryItemVersioned` event and an audit entry in the same transaction. The promotion rule that creates or finds the approved answer of a source content version is in place for the internal route, which is not registered yet.
- **Trade list routes.** The list, create, rename, retire and restore routes of `/api/v1/trades`. A rename that changes nothing writes nothing, a retired trade can be renamed, and every change writes one audit entry and no event.
- **Vendor register routes.** The list, create, read, edit, archive and restore routes of `/api/v1/vendors`. Only a Procurement user writes. Contacts and notes are shown to a Procurement user and a Tenant Admin and never in a list. A newly named trade is checked again under a shared lock in the write transaction, and a newly named prequalification document is checked with the Tender Service before it. Each change writes a `CompanyVendorChanged` event and an audit entry in the same transaction.
- **Client register routes.** The list, create, read, edit, archive and restore routes of `/api/v1/clients`. Contacts are stored encrypted, and each write commits its change event and audit entry in the same transaction.
- **Repository tooling around the service skeleton.** The image, the CI workflows and their guard scripts, the Helm chart, the blackbox stack with its Hurl, Schemathesis and WireMock suites, the end-to-end suite over the built binaries, and the documentation and Claude Code guides. The workflows keep the job names of the Tender Service, so the required checks and the OWASP dependency scan are the same.
- **Operator action required.** The chart renders the contact re-hash CronJob suspended and the restore repair Job only when `restoreRepair.enabled` is true, because the `jobs` binary has no `contact-rehash` or `restore-repair` command yet. The chart adds `database.jobUrlFile` for the `cr_job` pool beside the values of LLD §8.1.
