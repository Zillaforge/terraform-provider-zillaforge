# Terraform Provider Scaffolding (Terraform Plugin Framework)

_This template repository is built on the [Terraform Plugin Framework](https://github.com/hashicorp/terraform-plugin-framework). The template repository built on the [Terraform Plugin SDK](https://github.com/hashicorp/terraform-plugin-sdk) can be found at [terraform-provider-scaffolding](https://github.com/hashicorp/terraform-provider-scaffolding). See [Which SDK Should I Use?](https://developer.hashicorp.com/terraform/plugin/framework-benefits) in the Terraform documentation for additional information._

This repository is a *template* for a [Terraform](https://www.terraform.io) provider. It is intended as a starting point for creating Terraform providers, containing:

- A resource and a data source (`internal/provider/`),
- Examples (`examples/`) and generated documentation (`docs/`),
- Miscellaneous meta files.

These files contain boilerplate code that you will need to edit to create your own Terraform provider. Tutorials for creating Terraform providers can be found on the [HashiCorp Developer](https://developer.hashicorp.com/terraform/tutorials/providers-plugin-framework) platform. _Terraform Plugin Framework specific guides are titled accordingly._

Please see the [GitHub template repository documentation](https://help.github.com/en/github/creating-cloning-and-archiving-repositories/creating-a-repository-from-a-template) for how to create a new repository from this template on GitHub.

Once you've written your provider, you'll want to [publish it on the Terraform Registry](https://developer.hashicorp.com/terraform/registry/providers/publishing) so that others can use it.

## Requirements

- [Terraform](https://developer.hashicorp.com/terraform/downloads) >= 1.0
- [Go](https://golang.org/doc/install) >= 1.26.10

### Devcontainer Upgrade Note

`.devcontainer/devcontainer.json` mounts the persistent Docker volume `vscocde-golang-devcontainer` at `/go`, which can mask updated binaries in `/go/bin` from a rebuilt devcontainer image. After upgrading to Go `1.26.10`, existing devcontainer users should either stop and remove any existing devcontainer referencing that volume before removing the volume and rebuilding the container:

```shell
docker ps -a --filter volume=vscocde-golang-devcontainer
docker rm -f <container-id>
docker volume rm vscocde-golang-devcontainer
```

or reinstall the pinned Go `1.26`-compatible tools into `/go` from inside the container:

```shell
go install github.com/go-delve/delve/cmd/dlv@v1.27.2
go install honnef.co/go/tools/cmd/staticcheck@v0.8.2
go install golang.org/x/tools/gopls@v0.23.0
go install golang.org/x/tools/cmd/goimports@v0.54.0
go install github.com/golangci/golangci-lint/cmd/golangci-lint@v1.64.8
```

Verify the active Go toolchain and installed tool versions:

```shell
go version
golangci-lint --version
dlv version
staticcheck -version
gopls version
go version -m "$(command -v goimports)" | head -n 3
```

## Building The Provider

1. Clone the repository
1. Enter the repository directory
1. Build the provider using the Go `install` command:

```shell
go install
```

## Adding Dependencies

This provider uses [Go modules](https://github.com/golang/go/wiki/Modules).
Please see the Go documentation for the most up to date information about using Go modules.

To add a new dependency `github.com/author/dependency` to your Terraform provider:

```shell
go get github.com/author/dependency
go mod tidy
```

Then commit the changes to `go.mod` and `go.sum`.

## Using the provider

Fill this in for each provider

## Developing the Provider

If you wish to work on the provider, you'll first need [Go](http://www.golang.org) installed on your machine (see [Requirements](#requirements) above).

To compile the provider, run `go install`. This will build the provider and put the provider binary in the `$GOPATH/bin` directory.

To generate or update documentation, run `make generate`.

In order to run the full suite of Acceptance tests, run `make testacc`.

*Note:* Acceptance tests create real resources, and often cost money to run.

```shell
make testacc
```

### Acceptance Test Precheck

`make testacc` and `make testacc-precheck` use a shared three-stage precheck engine to catch missing configuration or cloud prerequisites in one aggregated report before live resources are created:

1. **Stage 1 — Local Configuration (no network I/O):** Validates `ZILLAFORGE_API_KEY` (JWT `header.payload.signature`), mutual exclusivity of `ZILLAFORGE_PROJECT_ID` and `ZILLAFORGE_PROJECT_SYS_CODE`, `ZILLAFORGE_REGION` (defaults to `legacy`; valid values: `legacy`, `ai-cloud`, `ai-trust`), and explicit `ZILLAFORGE_API_ENDPOINT` / `ZILLAFORGE_IDENTITY_ENDPOINT` URLs, aggregating all local input errors before resolving endpoints or issuing any SDK request.
2. **Stage 2 — Project Connectivity:** Initializes the SDK client with resolved endpoints and verifies project access via `Project()`.
3. **Stage 3 — Cloud Prerequisites (read-only `List` calls):** Validates flavors (`>= 1`), volume types (`>= 1`), VRM images (`sorted[0]` status `active`/`available`), networks (`sorted[0..N-1]` sorted by ID ascending each `ACTIVE`), and external-network router wiring (`router_id` + `extnetwork_id`/`extnetwork`) for floating-IP-binding fixtures. SDK transport/API errors are reported as fetch failures rather than zero counts. Successful `List` results (including empty lists) are cached per `(project, endpoints, prerequisite)` within a `go test` package process; fetch errors are not cached.

#### Full-Suite Gate (`ZILLAFORGE_PRECHECK_GATE`) and `-run` Argv Inspection

- `make testacc-precheck` runs `TestAccFullSuitePreCheck` with `ZILLAFORGE_PRECHECK_GATE=1`, validating the full prerequisite set and failing fast (`t.Fatalf`) even when credentials are absent.
- Generic `TF_ACC=1 go test ./internal/provider/` invocations (such as CI without credentials) leave `ZILLAFORGE_PRECHECK_GATE` unset, so `TestAccFullSuitePreCheck` skips and existing skip behavior is preserved.
- `make testacc` inspects `TESTARGS` via `scripts/test_has_run.sh` (argv-accurate scanning that stops at `-args`/`--args`/`--`, distinguishes boolean flags like `-v` from valued flags like `-coverprofile`, and exits `2` on bare/empty `-run`):
  - Without a `-run` filter, `make testacc` runs `make testacc-precheck` once before starting the suite.
  - With a valid `-run` filter, the full-suite gate is bypassed and each selected test validates only its own declared `TestAccPreCheckWithRequirements(...)` prerequisites.
  - Because Make expands single `$` in recipes, escape trailing `$` as `$$`:

```shell
# Run full precheck gate only
make testacc-precheck

# Run a targeted acceptance test (bypasses full-suite gate)
make testacc TESTARGS='-run=^TestAccKeypairResource_UserProvidedKey$$' PARALLEL=1
```

#### Optional `TF_ACC_IMAGES_*` Image-Filter Variables

`TF_ACC_IMAGES_REPOSITORY`, `TF_ACC_IMAGES_TAG`, `TF_ACC_IMAGES_TAG_PATTERN`, and `TF_ACC_IMAGES_TAG_SPECIAL` are optional:

- When unset, the full-suite precheck emits an informational `[i]` notice with the dynamically computed count of filtered image tests that will skip (derived from `internal/acceptancetest.FilteredImageTests`) and does not fail.
- When set, each applicable test validates the exact intersection it queries: repo+tag tests (`RepositoryAndTag`, `AttributeReference`) require the specified tag to exist as `active`/`available` within the specified repository (not merely each existing separately), and `TF_ACC_IMAGES_TAG_PATTERN` must be a valid `filepath.Match` glob matching at least one `active`/`available` tag.
- Targeted `-run` runs validate only the `TF_ACC_IMAGES_*` variable(s) declared by the targeted test.

#### Optional `TF_ACC_VOLUME_EXTEND_IN_USE` Variable

Extending an attached (`in-use`) volume depends on whether the target storage backend supports online volume extension:

- `TestAccVolumeAttachmentResource_ExtendInUse` is skipped by default unless `TF_ACC_VOLUME_EXTEND_IN_USE=1` is set in the environment.
- Set `TF_ACC_VOLUME_EXTEND_IN_USE=1` when running acceptance tests against an environment whose storage backend supports extending in-use volumes.
