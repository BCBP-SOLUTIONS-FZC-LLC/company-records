# Changelog

All notable changes are listed here, newest first. Versions follow `VERSIONING.md`.

## Unreleased

### Added

- **Client register routes.** The list, create, read, edit, archive and restore routes of `/api/v1/clients`. Contacts are stored encrypted, and each write commits its change event and audit entry in the same transaction.
- **Repository tooling around the service skeleton.** The image, the CI workflows and their guard scripts, the Helm chart, the blackbox stack with its Hurl, Schemathesis and WireMock suites, the end-to-end suite over the built binaries, and the documentation and Claude Code guides. The workflows keep the job names of the Tender Service, so the required checks and the OWASP dependency scan are the same.
- **Operator action required.** The chart renders the contact re-hash CronJob suspended and the restore repair Job only when `restoreRepair.enabled` is true, because the `jobs` binary has no `contact-rehash` or `restore-repair` command yet. The chart adds `database.jobUrlFile` for the `cr_job` pool beside the values of LLD §8.1.
