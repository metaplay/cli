# 0004. Confirm deletion against a live environment

## Context

Deletion permanently removes an environment and its data. A local alias
may point to an old stack. A display name, short ID or full ID can identify
a replacement by the time a script runs again. Access to new free
environments can also end while an existing allocation still occupies a
personal quota slot.

## Decision

Require a target on every invocation. Resolve it against live data and
reject stale aliases, conflicting project selectors and ambiguous matches
even in a terminal. In a terminal, show the organization, project,
environment name, ID, UUID and family, warn about data loss and require
the exact human ID. Outside a terminal and in JSON mode, require explicit
consent with `--yes`.

Send a single request using the verified UUID. Require evidence of a
managed free allocation. The portal can omit the profile family even
when it reports a free allocation. Accept the live free state on a
Metaplay-hosted environment unless an explicit family conflicts with it.
Leave paid and manual removals to project support.
A withdrawn creation offer must still allow the owner to clean up an
existing environment. The portal checks permission and readiness again
when it receives the request.

Return on acceptance. Only a confirmed release frees quota. Keep local
files intact so the user can run `metaplay update project-environments`
in the correct checkout after release.

## Alternatives and consequences

Scripts that may run twice should store the UUID and pass it on every run.
Resolving the same name again can delete a replacement. A missing target
can also mean a loss of access, so report the failed lookup without
claiming release or trying a different target.

Inspection never changes the allocation. A request still being sent or
already acknowledged normally needs no further action. One case needs
a separate confirmation. The stack may report no infrastructure while
the portal still counts the allocation. For an acknowledged request
with lifecycle `pending-removal` and infrastructure `not-provisioned`,
a repeated, confirmed delete asks the portal to verify absence and
record release. The portal skips sending another teardown in this state.
For a retryable request with the same observations, the portal also
checks for absence but may send removal again if infrastructure is ready.
A missing environment during lookup never triggers this request.

A lost response leaves the outcome uncertain. Inspect the same UUID with
`metaplay get env` before deciding what to do. When the portal marks
removal retryable, another confirmed invocation can retry that UUID.
When it requires support, direct the user to the project's support page.
Ownership may be uncertain while waiting for a stack report, so that
case also goes to support. Automatic retries would bypass that distinction.
Never create a replacement automatically. A new environment consumes
capacity and cannot restore the deleted data.
