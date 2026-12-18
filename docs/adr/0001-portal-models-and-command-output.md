# 0001. Keep Portal models separate from command output

## Context

Scripts use `metaplay get projects --format=json` to discover projects before
they have a local checkout. The Portal groups projects by organization. Its
API can add fields or operations independently of a CLI release. Scripts
depend on the CLI's field names, grouping and handling of empty results.

## Decision

Import a reviewed OpenAPI snapshot from a deployed Portal version. Check in
the snapshot and the Go models generated locally with the pinned generator.
Review them together and verify regeneration in CI. This keeps builds
reproducible and lets reviewers check that the Portal already serves the
operations a command will call.

Handwritten client methods use the generated models for Portal requests and
responses. Commands map the results to their own output types. For example,
`get projects` calls the organization name `organization` in JSON and keeps
an empty `projects` array for an organization with no visible projects.

Keep `projectId` as the human-readable ID used in `metaplay-project.yaml`.
Expose `organizationUuid` and `projectUuid` alongside it so scripts can use
the exact identifiers expected by UUID-based operations. Omit each UUID
that an older Portal leaves out. The text listing stays human-readable.

## Alternatives and consequences

Fetching a live schema during a build would make the result depend on the
server at build time. Printing generated responses directly would turn
unrelated API changes into changes to script output. Replacing `projectId`
with a UUID would break existing scripts and project lookups.

The explicit mapping adds code and tests. A new Portal field appears in
command output only when the command adopts it. The client must track UUID
presence because a missing UUID and an explicit all-zero UUID decode to
the same Go value.

[ADR 0005](0005-environment-user-contract.md) applies the same snapshot
discipline to direct environment requests. The two API documents are
generated and reviewed independently.
