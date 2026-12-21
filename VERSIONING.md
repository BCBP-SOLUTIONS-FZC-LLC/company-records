# Versioning

The service follows semantic versioning on its published contracts: `api/openapi.yaml` and `api/asyncapi.yaml`.

| Change | Version part |
| :--- | :--- |
| A route, field or event removed or changed incompatibly | Major |
| A route, optional field, event or error code added | Minor |
| A fix with no contract change | Patch |

Rules:

- A route that leaves `NotBuilt` adds an operation the contract already holds. It is a minor version.
- From the first deployed release, a schema migration is always additive within a major version. A column is dropped only after a release that no longer reads it.
- Each event type keeps its own schema version in AsyncAPI. A consumer must accept unknown fields.
- A release registers its event schemas in the schema registry before its server starts. The relay publishes each payload framed with the registry version of its schema, found by the schema definition the release embeds, and does not start for a type the registry lacks. A schema change is therefore registered first (`make schema-verify` checks) and deployed after.
- A new required environment variable is a breaking change for an operator and is listed under `Operator action required` in `CHANGELOG.md`.
- Release tags are `vMAJOR.MINOR.PATCH`. `CHANGELOG.md` lists each release.
