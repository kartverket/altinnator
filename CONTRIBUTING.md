# Contributing guides
## Prerequisites

- [Docker Desktop](https://www.docker.com/products/docker-desktop/): install it and keep it running. It hosts the local Kind cluster.
- [mise](https://mise.jdx.dev/getting-started.html): manages the pinned development tools (Go, `kubectl`, `kind`, etc.).
  You don't need to install it up front. The **Altinnator** run configuration and the install script below prompt you to install it if it's missing.

## Getting started

- JetBrains IDE: press play on the **Altinnator** run configuration. It installs the pinned tools, creates the Kind cluster and starts the controller.
- Terminal: install mise once, then run tasks with `mise run <task>`:

```bash
./scripts/install-mise.sh   # prompts to install mise if missing
mise run dev:run            # run the controller locally, with the pinned tools and Kind cluster
```

- If mise is already installed, just run `mise run dev:run`.
- Go version comes from `go.mod`; `mise.toml` pins the other tools.
- Local cluster: Kind cluster `altinnator`, context `kind-altinnator`. Override with `KIND_CLUSTER_NAME` and `KUBECONTEXT`.

> [!IMPORTANT]
> **Set the mise-installed Go as GOROOT in JetBrains.** `mise install` registers it in `.idea/workspace.xml`, but the IDE
> only reads it when the project opens. If the project was already open (e.g. first press of play), click **Set up Go** in the
> *Go SDK is not specified for this project* banner (or **Settings → Go → GOROOT**) and select
> `~/.local/share/mise/installs/go/<version>`.
> After a Go version bump, run `mise install` again to update it.

## Run Altinnator locally

### Environment variables

Altinnator gets its Maskinporten tokens from [Texas](https://github.com/nais/texas), which answers on
`http://localhost:3000/api/v1/token`: next to Altinnator in its pod in kind, or from [compose.yaml](compose.yaml) when
Altinnator runs on your host. Texas holds the Maskinporten client and its key, so Altinnator never sees the key. Three
files in `config/manager/base` hold the configuration:

- `.env` becomes the ConfigMap `altinnator-env`, Altinnator's configuration. `ALTINNATOR_ALTINN_PLATFORM_BASE_URL`
  is where Altinnator reaches Altinn: the Altinn mock on `http://localhost:8090`, through the port-forward that
  `mise run compose:up` starts. In kind, `localhost` is the pod itself, so `deployment.yaml` sets it to
  `http://altinn-mock:8090`, the mock that `mise run deploy` runs in the cluster.
- `texas.env` becomes the ConfigMap `altinnator-texas`, Texas's settings that are not secret: the Maskinporten client
  ID, the addresses Texas listens on, and the well-known URL where Texas finds Maskinporten, which in kind is the
  Altinn mock at `http://altinn-mock:8090`. [compose.yaml](compose.yaml) reads it and `maskinporten.env` too, and only
  sets what differs for Texas on your host.
- `maskinporten.env` becomes the Secret `altinnator-maskinporten`, which only Texas reads. It holds the Maskinporten
  client's key. It is committed, and holds a made-up key that only the mock accepts. Altinnator only runs locally
  against the mock, never against TT02 or PROD, so never put a real key in it.

### Run on your host machine

- IDE: run the **Altinnator** configuration (runs **Setup** first, loads `config/manager/base/.env`). Stop with the
  stop button.

> [!IMPORTANT]
> The JetBrains [EnvFile](https://plugins.jetbrains.com/plugin/7861-envfile) plugin must be installed, otherwise the
> environment variables from `config/manager/base/.env` are not loaded when running in the IDE.

- Terminal (after installing mise, see above):

```bash
mise run dev:run
```

- Both run the webhook too. They install cert-manager and `config/webhook-local`, which makes Kubernetes call the
  webhook on your host through `host.docker.internal`, and copy its certificate to `webhook-certs/`.

### Run the Altinn mock and Texas

For Altinnator on your host, `mise run compose:up` runs the Altinn mock in kind and port-forwards it to
`localhost:8090`, and runs Texas with [compose.yaml](compose.yaml) on `localhost:3000`. Texas gets its Maskinporten
tokens from the mock through the port-forward, at `host.docker.internal:8090`. The Texas image is pinned once, in
`config/manager/kustomization.yaml`, and the task passes it to Compose:

```bash
mise run compose:up     # stop with Ctrl+C, which also stops the port-forward
mise run compose:down   # remove the Texas container
```

### Run in the local cluster

- Installs cert-manager, which gives the webhook its certificate, then builds the images, loads them into Kind, applies
  resources and waits for readiness. The Altinn mock runs beside Altinnator, at `http://altinn-mock:8090` inside the
  cluster:

```bash
mise run deploy
mise run undeploy   # remove the deployment
```

### Clean up the local cluster

The local Kind cluster is created automatically and stays around between runs. When you no longer need it, or want to
start from scratch, delete the cluster and everything in it with:

```bash
mise run cluster:clean
```

The next `mise run dev:run`, `mise run deploy` or `mise run chainsaw:test-all` creates a fresh cluster.

## Running tests

- Unit/integration tests use [envtest](https://github.com/kubernetes-sigs/controller-runtime/blob/main/tools/setup-envtest/README.md) 
(first run downloads binaries):

```bash
mise run test
```

- The behavioral tests use [Ginkgo](https://onsi.github.io/ginkgo/) and [Gomega](https://onsi.github.io/gomega/).
  Tests of CRD validation are among them, next to the types in [api/v1alpha1](api/v1alpha1), and run against envtest.
  For the best experience writing and running them in a JetBrains IDE, install the
  [Ginkgo plugin](https://plugins.jetbrains.com/plugin/17554-ginkgo). It requires:
  - IntelliJ IDEA Ultimate or GoLand (it relies on the Go plugin).
  - The Ginkgo CLI as test executor. Install it from the project root, which picks the version in `go.mod`:
    `go install github.com/onsi/ginkgo/v2/ginkgo`. See the [Ginkgo documentation](https://onsi.github.io/ginkgo/#installing-ginkgo) for details.

- Tests of the Altinn mock and of getting an Altinn token start [Texas](https://github.com/nais/texas) in Docker with
  [Testcontainers](https://golang.testcontainers.org/), through `internal/texastest`, so `mise run test` needs Docker
  running. Testcontainers finds
  Docker Desktop on its own. With Colima, set
  `DOCKER_HOST=unix://$HOME/.colima/default/docker.sock` and `TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE=/var/run/docker.sock`.

- End-to-end tests use [Chainsaw](https://kyverno.github.io/chainsaw/). They need Altinnator running against the
  Altinn mock in kind: `mise run deploy`, or `mise run dev:run` or the IDE together with `mise run compose:up`. They
  read the mock, and change it like a change made in Altinn, through the API server, and need
  [jq](https://jqlang.org/) on your `PATH`:

```bash
mise run chainsaw:test-all
mise run chainsaw:test-single test/chainsaw/<kind>/<test>
```

## Linting

- Linting uses [golangci-lint](https://golangci-lint.run/), configured in `.golangci.yml` and installed by mise.
- CI runs `mise run lint` on pull requests, so run it locally first:

```bash
mise run lint       # check
mise run lint:fix   # check and apply automatic fixes
```

## Git conventions

### Commit strategy

- Separate features, bug fixes, and refactorings into different commits.
- Each commit should represent one logical change that compiles and passes tests on its own.
- Do not mix refactoring or unrelated changes with feature changes in the same commit.
- Keep changes and their corresponding tests in the same commit.

### Commit messages

- Limit the subject line to 50 characters.
- Capitalize the subject line.
- Use the imperative mood in the subject line.
- Do not end the subject line with a period.
- Separate the subject from the body with a blank line.
- Wrap the body at 72 characters.
- Use the body to explain what and why, not how.

Example:
```
Add secretRef support for Entra ID config

Previously, Entra ID credentials could only be configured via an
inline AzureAdApplication or by referencing an existing one. This
adds a third path: sourcing credentials directly from existing
Kubernetes secrets, mirroring the existing Maskinporten secretRef
behaviour.
```

## Managing dependencies and patching vulnerabilities

### Managing Kubernetes versions
This version is defined in the top of the `[env]` section in [mise.toml](mise.toml), and is used when running locally and 
when testing in CI/CD. Version should match the version running in your production Kubernetes cluster.

### Managing helper tools
Versions for helper tools like Kustomize, Chainsaw, Kubectl etc. are defined under the `[tools]` section in [mise.toml](mise.toml). 
Versions should be updated either regularly, or as is required when updating other dependencies (such as upgrading 
Chainsaw when updating Go version).

### Updating Go version
#### Updating Go version
1. Find a desired stable Go version [on the go.dev website](https://go.dev/dl/#stable)
2. Investigate changes between current and desired version, for instance through [the go release history page](https://go.dev/doc/devel/release),
   or by googling "Go <old_version> to <new_version> migration guide"
3. Ensure there exists a compatible Chainsaw version for the chosen Go version, for instance by checking [the latest Chainsaw releases](https://github.com/kyverno/chainsaw/releases).
   The version of Chainsaw must support the same major and minor version as your chosen Go version. Patch versions may
   typically be updated without updating Chainsaw. If necessary, update the Chainsaw tool version in [mise.toml](mise.toml)
4. Update Go version in `go.mod`
5. Perform dependency updates for direct dependencies with `go get -u ./...`
6. Run `go mod tidy`

#### Updating Golang base image version
1. Find a Golang docker image [on Docker Hub](https://hub.docker.com/_/golang/tags) corresponding to the Go version you
   updated to previously. As of August 2026, this is called "1.26.6-alpine3.24".
2. Copy the "index digest" (top left), and paste into all relevant dockerfiles:
   1. Dockerfile
   2. Dockerfile.goreleaser
   3. Dockerfile.altinnmock
