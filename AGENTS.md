# AGENTS.md

Guidelines for AI coding agents working in this Go CLI repository.

## Workflow

- Keep the main checkout on `main`. Do not make changes or switch branches there.
- Keep the main checkout current: run `git pull` in it before creating a worktree.
- Make every change in its own worktree under `.worktrees/<name-of-change>`:
  ```bash
  git worktree add .worktrees/<name-of-change> -b <branch-name> main
  ```
- Land all work as a pull request against `main`. Never push directly to `main`.
- On every new PR, run the tests (`make test`), `/simplify` and `/code-review`, and address their findings before requesting review.
- After the PR merges, pull `main` and delete the worktree and local branch:
  ```bash
  git worktree remove .worktrees/<name-of-change>
  git branch -D <branch-name>
  ```

## Build, Test, and Lint Commands

```bash
# Build
make                    # Build CLI (outputs to dist/metaplay[.exe])

# Test
make test               # Run all unit tests
go test -run TestName ./pkg/metaproj    # Run single test by name

# Before committing (CI enforces this)
go mod tidy             # Required - CI fails if this causes changes

# Development - run without building
go run . -p ../MyProject debug shell
```

## Project Architecture

This is a Go CLI for managing Metaplay projects and cloud environments.

### Entry Point
`main.go` -> `cmd.Execute()` -> `cmd/root.go`

### Package Structure
- **`cmd/`** - CLI commands (Cobra). Each command implements `CommandOptions` interface.
- **`pkg/`** - Core business logic:
  - `auth/` - Authentication and session management
  - `envapi/` - Environment API (Kubernetes, Docker, secrets)
  - `metaproj/` - Project config (`metaplay-project.yaml`)
  - `portalapi/` - Metaplay Portal API client
  - `helmutil/` - Helm chart utilities
  - `kubeutil/` - Kubernetes utilities (debug containers, file copy, pod management)
  - `styles/` - Terminal output styling
  - `testutil/` - Test utilities (background server, containers)
- **`internal/`** - Internal packages:
  - `tui/` - Terminal UI (dialogs, task runners)
  - `version/` - Version management

## Code Style Guidelines

### File Header
Every `.go` file must start with the copyright header:
```go
/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */
```

### Naming Conventions
- **Command option structs**: `<action><resource>Opts` (e.g., `deployGameServerOpts`)
- **Flag variables**: `flag<Name>` prefix (e.g., `flagVerbose`, `flagHelmChartVersion`)
- **Argument variables**: `arg<Name>` prefix (e.g., `argEnvironment`)

### Error Handling

Use `clierrors` (`internal/errors`) for all user-facing errors. **Never** use `log.Error()` + `os.Exit()` — return errors instead and let `runCommand()` in `cmd/root.go` handle display and exit codes.

```go
import clierrors "github.com/metaplay/cli/internal/errors"

// Runtime errors (exit code 1) — something failed during execution
return clierrors.New("Docker is not responding")
return clierrors.Wrap(err, "Failed to build image")
return clierrors.Newf("Project '%s' not found", name)

// Usage errors (exit code 2) — bad arguments/flags, shows usage help
return clierrors.NewUsageError("Missing required argument: ENVIRONMENT")
return clierrors.WrapUsageError(err, "Invalid --since-time format")

// Add actionable suggestions and context
return clierrors.New("No game server pods found").
    WithSuggestion("Deploy a game server first with 'metaplay deploy server'").
    WithDetails("Checked namespace: " + ns)

// Wrap with cause (shown dimmed in output)
return clierrors.Wrap(err, "Failed to connect to Docker").
    WithSuggestion("Make sure Docker Desktop is running")
```

**Rules:**
- `Prepare()` errors are typically usage errors (`NewUsageError`/`NewUsageErrorf`)
- `Run()` errors are typically runtime errors (`New`/`Wrap`/`Newf`)
- Always include a `WithSuggestion()` when the user can take a specific action to fix the issue
- Use `WithDetails()` for extra context (valid values, available options, etc.)
- Keep messages concise and capitalize the first word
- Internal (non-user-facing) errors may use `fmt.Errorf("...: %w", err)`
- Use `log.Panic().Msgf()` only for programming errors (unreachable states)

### Error Wrapping

Wrap causes with `%w`, never `%v` or `%s`, so `errors.Is`/`errors.AsType` can see
through them. CI enforces this via `errorlint`. A handful of sites deliberately
flatten the cause and carry a `//nolint:errorlint` explaining why — read
`internal/version/update.go` first, where flattening is load-bearing and a test pins it.

`errorlint` only checks `fmt.Errorf`. It cannot see the format strings of
`clierrors.Newf`/`Wrapf`/`NewUsageErrorf`, so a `%v` on an error there passes CI
silently. Those need the same care by hand.

Review `golangci-lint run --fix` output hunk by hunk; never take it on trust. Its
errorlint fixer has dropped a condition while rewriting a type assertion, loosened tests
from "this exact error" to "somewhere in the chain", and broken a documented `%v`
contract.

When adding a `%w`, check whether the wrapped error can be a `*CLIError`. If it can,
`displayError` starts printing that error's message instead of the outer one, and
usage help stops being shown.

### Interactive Mode
The CLI auto-detects CI environments and disables interactive mode when:
- No terminal is available
- `--verbose` flag is set
- CI environment variables are present (`CI`, `GITHUB_ACTIONS`, etc.)

### Logging and TODOs
- Use zerolog (`github.com/rs/zerolog/log`) for logging.
- Write TODO comments as `// \todo` (backslash style).

### Terminal Output Styling
Use the `pkg/styles` package for consistent output:
```go
styles.RenderTitle("Deploy Server")      // Blue, bold
styles.RenderSuccess("Done")             // Green
styles.RenderError("Failed")             // Red
styles.RenderTechnical("env-name")       // Blue (for IDs, values)
styles.RenderMuted("optional info")      // Gray
styles.RenderPrompt("metaplay deploy")   // Orange, bold (commands)
```

### Commands
Commands live in `cmd/` and implement `CommandOptions`: `Prepare()` validates arguments and flags, `Run()` does the work. Embed `UsePositionalArgs` for positional arguments. Copy the structure of these examples:
- `cmd/secrets_delete.go` - minimal command with required positional arguments
- `cmd/database_snapshot_list.go` - optional argument, flags, usage-error validation, `--format=json`
- `cmd/database_snapshot_delete.go` - destructive command with interactive picker, confirmation dialog and `--yes` for non-interactive mode
