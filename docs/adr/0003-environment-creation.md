# 0003. Submit an environment creation request once

## Context

The project overview can contain several options with identical family
and size. Another member can consume capacity between listing and
confirmation. A connection can also drop after the Portal starts work
and before the CLI receives the receipt.

## Decision

Read the live project and ask the user to confirm the project, option
and name. Use the option ID exactly as advertised. In unattended use,
require an explicit project, option, display name and `--yes`. A stale
option sends the user back to `get env --available`. Choosing a replacement
by family and size could consume capacity the user never selected.

Send one creation request. A valid acceptance receipt identifies the
environment by UUID and human ID. Return immediately with the inspection
command. Provisioning can outlive the terminal session, and callers may
have no checkout. Keep `update project-environments` a separate action the
user can take in the right checkout once the environment is ready.

## Alternatives and consequences

Retrying after a timeout could create another environment. Following a
redirect could send the same request twice. On an uncertain acknowledgment,
read the original project's status once, even if the submission was
interrupted. A matching name can belong to a concurrent request, and the
new environment may take time to appear. Only the original receipt can
confirm which environment the request created.

Return `CREATION_UNCERTAIN` with the project UUID, `details.reconciled`
indicating whether the read succeeded, and `details.candidates` listing
matching UUIDs for inspection. Zero, one and several matches all require
verification before another attempt. The command exits with a runtime
error for an uncertain outcome. A user interrupt retains the CLI's
interrupt exit code.
