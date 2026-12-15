# 0003. Submit an environment creation request once

## Context

The project overview can contain several options with identical family
and size. Another member can consume capacity between listing and
confirmation. A connection can also drop after the portal starts work
and before the CLI receives the receipt.

## Decision

Read the live project and ask the user to confirm the project, option
and name. Outside a terminal, require an explicit project, option, display
name and `--yes`.

People name an option by its label, family and size joined as in
`development-small`. A 43-character identifier is hard to read, compare and
type. Resolve the label against the live project when submitting. A label
that no available option carries sends the user back to
`get env --available`. Never pick a different family or size in its place:
that could consume capacity the user never selected. A label shared by
several options is refused, and the error lists their exact option IDs,
which `--option` also accepts. In a terminal, choose from the same list
dialog that selects the organization and the project. Options never get
positional numbers, which would shift whenever availability changes.

A declined prompt ends the command without an error, as other confirmations
in the CLI do. No request has been sent at that point.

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

## Service-advertised free options

The live project overview also determines whether to offer free capacity.
Visibility can change between listing and submission. Free is one more
option, labeled `free`, and needs no flag of its own. The label resolves to
the exact advertised ID and grants no access. Help does not mention it, so
nothing announces free before the portal offers it. If the offer is absent,
disappears or the portal refuses it, stop. Substituting another
option could consume a different entitlement without consent.

A personal limit applies across organizations. Report the service's usage
count independently of the visible occupants. Permissions can hide rows,
and sleep or pending deletion can still occupy a slot. State the limit once,
name each visible environment with its state, and say when others are in
projects the caller cannot access. JSON also carries an inspection command
for each visible environment. Leave removal to a separate decision.
Shared capacity can run out while the caller still has personal quota.
In that case explain availability and offer waitlist guidance only when
the service reports eligibility.

## Waitlist consent and membership

A claim asks for an environment. A waitlist signup records interest and
can succeed while the claim still fails. Treat membership as a separate
account operation. Check it before an interactive invitation and offer
signup only when the portal confirms shared exhaustion and eligibility.
Personal quota alone never triggers an invitation. Joining requires an
affirmative answer or an explicit standalone join command. JSON mode
never answers a prompt.

Use the original project UUID for signup so the portal can check current
eligibility. Capacity can return between checking and joining. Report
that result and let the caller refresh their options. Automatically creating
an environment would exceed the consent given for signup.

A successful standalone signup returns zero. After a failed claim, even
a successful signup leaves the creation exit code at one and tells the
caller that no environment was created. Confirm the signup on its own line
before reporting the failed creation, so the two outcomes do not read as one. Account status and leaving remain
available independently of the current project's offers, including when
access to new claims has ended.
