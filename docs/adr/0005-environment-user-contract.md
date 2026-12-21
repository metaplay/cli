# 0005. Generate direct environment requests from a user API snapshot

## Context

Installed commands and stacks upgrade independently. Database commands read
features per shard before selecting a snapshot or rollback operation. They
must continue to work on a stack that serves those routes without any
general protocol negotiation.

## Decision

Keep a reviewed, self-contained user API snapshot under `internal/tenantapi`.
Generate the relative request and response types locally. Keep authentication,
the configured URL prefix and error handling in the existing HTTP transport.
The generator accepts only tenant paths using the user credential scheme.
Start with the existing database capabilities read. An empty shard list is
a successful answer. A failed request cannot establish that answer.

Keep environment creation, deletion and ordinary inspection on the Portal API
as described in [ADR 0002](0002-live-environment-inspection.md). A direct read
uses the environment's own access rules. Failure must never switch identities.

## Consequences

Run `go run ./internal/cliapi -tenant snapshot.json` to adopt a reviewed
document and `go run ./internal/cliapi -tenant -check` to verify generation.
Review the snapshot and bindings together. A test checks reproducibility.
Keep command output independent of generated representations.
