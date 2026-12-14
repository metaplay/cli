# 0002. Inspect live environments separately from game servers

## Context

A project can have provisioned infrastructure before its first game server
deployment. A member can see the environment in the Portal even when the
stack is unreachable or access to the server is restricted. A checkout can
also predate the environment or contain aliases for a different stack.

## Decision

Use one read-only command. `get environment` (alias `get env`) lists the
project. Supplying a target inspects one environment. The Portal supplies
the current inventory, infrastructure observations and game server status.
`--available` filters that same overview locally, grouping capacity by
option ID. Two options with the same family and size can have different IDs.

Resolve a project by UUID, human ID, explicit project directory, current
checkout, then interactive selection. Explicit selectors must agree.
An environment UUID can go straight to inspection without a checkout.
Verify names and human IDs against the live inventory. A local alias must
match both the human ID and stack domain. Reject stale aliases, and ask
the user to choose between ambiguous matches. Scripts get candidate UUIDs
in the error instead of a prompt. Recheck the selected identity when
fetching details so a changed target cannot silently redirect the read.

Keep infrastructure and server observations separate. A dash in the server
column is expected while an environment sleeps or provisions. An absent
deployment and a failed observation convey different information. Preserve
the observations in JSON and mark incomplete results with `partial`. This
lets scripts use the data that was available even if a stack read fails.

## Alternatives and consequences

Using the local environment list as the inventory would miss new environments.
Refreshing it on every read could change a checkout during inspection. These
commands only consult project files for selection and authentication.

Requiring direct stack access for the entire listing would lose useful Portal
data during an outage. Request selected deployment fields with `--details`
only for an individual environment. A project-specific login still uses
`get environment-info` or `get env-info`. Both names retain their direct
target resolution and existing text and JSON formats. That means maintaining
two inspection paths, but scripts can continue to consume the original stack
response, which may contain sensitive fields. The new JSON format exposes
only selected fields and keeps raw service errors out of the result.
