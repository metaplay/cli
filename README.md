# Metaplay CLI

## Description

The `metaplay` command-line tool is used to manage projects using Metaplay, to build and deploy the game server into the cloud, and to interact with the cloud environments.

![Metaplay CLI Build](images/cli-build.gif)

## Installation

The installation is easiest using any of the supported package managers or install scripts.

### On macOS

Using [Homebrew](https://brew.sh/) (recommended):

```bash
brew tap metaplay/homebrew-tap
brew install metaplay
```

Using install script:

```bash
bash <(curl -sSfL https://metaplay.github.io/cli/install.sh)
```

### On Windows

Using [Scoop](https://scoop.sh/) (recommended):

```bash
scoop bucket add metaplay https://github.com/metaplay/scoop-bucket
scoop install metaplay
```

Using [Chocolatey](https://chocolatey.org/):

```bash
choco install metaplay
```

### On Linux

Using install script:

```bash
bash <(curl -sSfL https://metaplay.github.io/cli/install.sh)
```

### Direct Download

You can find the latest release on our [Github releases page](https://github.com/metaplay/cli/releases/latest).

* We provide 64-bit builds for Linux, macOS (both Intel and Apple Silicon), and Windows.

* Download the correct archive for your OS and CPU architecture as indicated on the filename (e.g. `MetaplayCLI_0.1.0_Linux_x86_64.tar.gz`).

* Unpack the contents into a directory that is included in your `PATH` environment variable, or create a new directory and add it to your `PATH`.

* Now you can run the `metaplay` executable in your terminal and it will output further instructions. See section [Usage](https://github.com/metaplay/cli?tab=readme-ov-file#usage) for details.

## Usage

### Find Project IDs

After signing in with `metaplay auth login`, run `metaplay get projects` from
any directory to list the projects you can access. For scripts, use
`metaplay get projects --format=json`. Each organization includes its
`organizationUuid` and a list of projects. Each project includes its
`projectUuid` and the human-readable `projectId` used in `metaplay-project.yaml`.
Older Portals may omit either UUID.

### Inspect Cloud Environments

Run `metaplay get env` in a project to see infrastructure and game server
status side by side. Outside a checkout, use the project UUID from
`metaplay get projects --format=json`.

```bash
metaplay get env --project-uuid "$PROJECT_UUID" --format=json
metaplay get env --project-uuid "$PROJECT_UUID" --available
metaplay get environment "$ENVIRONMENT_UUID" --details
```

The first command lists each environment's `environmentUuid`. Use that UUID
to inspect one environment, even before its first server deployment.
`--available` shows capacity and reasons a choice may be unavailable.
`--details` also contacts the stack for endpoints, ports and infrastructure
details. For direct inspection with a project-specific login, use
`metaplay get environment-info`.

In JSON mode, check `partial` on a successful listing or inspection. A
missing observation can leave part of the status unknown. A failed command
returns an `error` object with a `code`, `message` and `nextStep`. Exit codes
are 0 for successful reads, including partial results, 1 for runtime errors
and 2 for usage errors. These commands leave project files untouched.

### Create a Cloud Environment

Run `metaplay create env` to choose an available environment and confirm its
name. For automation, select a project and use the exact option ID shown by
the Portal for that project.

```bash
metaplay get env --project-uuid "$PROJECT_UUID" --available --format=json
metaplay create env --project-uuid "$PROJECT_UUID" --option-id "$OPTION_ID" \
  --name "QA East" --yes --format=json
```

An `accepted` receipt means provisioning has started. Run the returned
`inspectCommand` to check readiness. Once ready, run
`metaplay update project-environments` in your checkout to update local files.
If you see `CREATION_UNCERTAIN`, inspect the project before doing anything
else. Resubmitting can consume additional capacity.

### Integrate Metaplay SDK to Your Game

You can add Metaplay SDK to your existing game using the integration wizard in the CLI by running:

```bash
MyProject$ metaplay init project
```

This will link your local project to the [Metaplay Portal](https://portal.metaplay.dev), download and extract the SDK, and add the game-specific backend project.

For a new game, see the [Sample Projects](https://docs.metaplay.io/introduction/sample-projects-overview) documentation for ready-to-run samples and starter projects to build on.

### Build and Deploy Server to Cloud

You must run the steps in the same directory as your `metaplay-project.yaml` project config file
is located.

First, build the game server docker image.

```bash
MyProject$ metaplay build image <image>:<tag>
```

Then, deploy the game server to an environment:

```bash
MyProject$ metaplay deploy server <environment> <image>:<tag>
```

The command also pushes the docker image to the environment's registry.

### View Game Server Logs

To get logs from your game server running in the cloud, use the following:

```bash
metaplay debug logs ENVIRONMENT
```

By default, it shows time-ordered logs from all pods, but you can also only target a single pod with:

```bash
metaplay debug logs ENVIRONMENT --pod=POD_NAME
```

It's enough to provide only the environment ID's suffix. For example, in project `lovely-wombats-build`, the environment `lovely-wombats-build-quickly` can be targeted with just:

```bash
metaplay debug logs quickly
```

Alternatively, you can run the command without any parameters and the CLI will ask you the project and environment:

```bash
metaplay debug logs
```

### Kubernetes Access

To access the Kubernetes control plane for your environment, you can do the following:

```bash
# Get the kubeconfig file for the environment.
metaplay get kubeconfig ENVIRONMENT -o <pathToKubeconfig>
# Configure kubectl to use the kubeconfig file.
export KUBECONFIG=<pathToKubeconfig>
# Check the status of your pods.
kubectl get pods
```

By default, the generated `kubeconfig` file will invoke the `metaplay` CLI itself to resolve the credentials used to communicate with the Kubernetes control plane.

### Using in CI Jobs

For detailed instructions on how to set up your CI system, see the [Setup CI Pipeline](https://docs.metaplay.io/cloud-deployments/setup-ci-pipeline.html) guide.

### Tips & Tricks

#### Working Directory

It's generally easiest to run the `metaplay` CLI in your project directory, i.e., where `metaplay-project.yaml` is located. This way the CLI knows the project you're working with and can target operations to operate on that.

If you wish to run in another directory, provide the path to the project directory with `-p <pathToProject>`.

#### Troubleshooting the CLI

If you have any issues running a command, give it the `--verbose` flag to get more detailed output on what is happening, e.g.:

```bash
metaplay deploy server <environment> <image>:<tag> --verbose
```

#### Multiple Sessions

The CLI supports storing multiple sessions at the same time. This can be useful when working with projects that use 3rd party authentication instead of Metaplay Portal for their authentication.

The authentication provider is determined from the `metaplay-project.yaml` and thus any authentication operations are dependent on the project in the context of which the CLI is run.

#### Headless Login

When there's no browser on the machine, such as over SSH, in a container or when a coding agent runs the CLI, sign in with:

```bash
metaplay auth login --no-browser
```

### Support & Feature Requests

If you have a paid support contract with Metaplay, you can open a ticket on the [Metaplay portal's support page](https://portal.metaplay.dev/orgs/metaplay/support).

### Development

If you develop the CLI or the Metaplay platform, see [DEVELOPMENT.md](DEVELOPMENT.md) for building and testing the CLI, for development builds and update channels, and for running it against a local or test environment.

## License

This module and all files within are distributed under the Apache-2.0 license.
