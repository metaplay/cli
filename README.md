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
status side by side. Outside a checkout, name the project with its ID from
`metaplay get projects`.

```bash
metaplay get env --project-id blue-game
metaplay get env "QA East" --project-id blue-game
metaplay get env blue-game-qa --details
metaplay get env --project-id blue-game --available
```

The first command lists each environment's display name and ID. Inspect one
by ID, display name or UUID, even before its first server deployment.
`--details` also contacts the stack for endpoints, ports and infrastructure
details. `--available` lists what can be created, by a label such as
`development-small`, and the reasons a choice may be unavailable. For direct
inspection with a project-specific login, use `metaplay get environment-info`.

Scripts should add `--format=json` and select by UUID with `--project-uuid`
and the `environmentUuid` of each listed environment.

In JSON mode, check `partial` on a successful listing or inspection. A
missing observation can leave part of the status unknown. A failed command
returns an `error` object with a `code`, `message` and `nextStep`. Exit codes
are 0 for successful reads, including partial results, 1 for runtime errors
and 2 for usage errors. These commands leave project files untouched.

### Create a Cloud Environment

Run `metaplay create env` in a terminal to pick the kind of environment, name
it and confirm. Options are named by family and size, such as
`development-small`. `metaplay get env --available` lists them for a project.

```bash
metaplay create env --project-id blue-game
metaplay create env --project-id blue-game --option development-small \
  --name "QA East" --yes
```

Scripts add `--format=json` and can select the project by UUID. If two options
of a project share a label, pass the `optionId` of the one you mean to
`--option`.

The command returns once provisioning has started, which can take 10–15
minutes. Check progress with `metaplay get env` and the environment ID. Once
it is ready, run `metaplay update project-environments` in your checkout to
update local files. In JSON, the receipt has the status `accepted` and an
`inspectCommand`. If you see `CREATION_UNCERTAIN`, inspect the project before
doing anything else. Running the command again can create a second
environment.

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

Build the game server docker image and deploy it to an environment:

```bash
MyProject$ metaplay deploy server <environment> --build
```

The command builds the image, pushes it to the environment's registry, and deploys it.

To build and deploy as separate steps, for example in a CI pipeline, use `metaplay build image` and pass the
image to `metaplay deploy server`:

```bash
MyProject$ metaplay build image <image>:<tag>
MyProject$ metaplay deploy server <environment> <image>:<tag>
```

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
