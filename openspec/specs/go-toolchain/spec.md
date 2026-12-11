# go-toolchain Specification

## Purpose

Defines the minimum Go toolchain version contract for `terraform-provider-zillaforge`, its tagged `github.com/Zillaforge/cloud-sdk` dependency alignment, container and CI linting compatibility, and developer documentation prerequisites.

## Requirements

### Requirement: Module minimum Go version directive
Both the provider module (`go.mod`) and the generator tools module (`tools/go.mod`) SHALL declare `go 1.26.10` as their minimum Go language and toolchain version. All provider packages MUST compile, pass `go vet`, pass offline unit and Terraform loopback tests, and run `make generate` cleanly under Go `1.26.10` without functional or schema regression.

#### Scenario: Module directives specify Go 1.26.10
- **WHEN** a developer or Go toolchain inspects `go.mod` and `tools/go.mod`
- **THEN** both files MUST declare `go 1.26.10` and `go mod verify` MUST succeed in both modules

#### Scenario: Full build, vet, test, and generation verification under Go 1.26.10
- **WHEN** `go build -v ./...`, `go vet ./...`, `go test -v -race -count=1 ./internal/provider/... ./internal/vps/... ./internal/modifiers/... ./internal/validators/...`, and `make generate` are executed with Go `1.26.10`
- **THEN** every command MUST succeed with zero unexpected documentation diffs and zero functional or schema regressions

### Requirement: Tagged cloud-sdk v0.0.2 dependency contract
The provider module (`go.mod`) SHALL depend on tagged release `github.com/Zillaforge/cloud-sdk v0.0.2`. Structured SDK error classification and server `DELETING` status checks SHALL delegate to `cloud-sdk` `v0.0.2`'s exported error-classification predicates and `ServerStatusDeleting` constant while preserving all existing managed-resource drift and delete-polling contracts.

#### Scenario: Module pins tagged cloud-sdk v0.0.2
- **WHEN** a developer inspects `go.mod` and runs `go mod verify`
- **THEN** `github.com/Zillaforge/cloud-sdk` MUST be pinned to `v0.0.2` (not a pseudo-version) and `go.sum` verification MUST succeed

#### Scenario: SDK error classification and DELETING status alignment preserves drift behavior
- **WHEN** provider error-classification unit tests, delete-polling unit tests, and managed-resource drift loopback tests execute against `cloud-sdk v0.0.2`
- **THEN** HTTP `404`, `409`, `401`/`403`, transient `429`/`500..599`/network/timeout/`*net.OpError`/`*net.DNSError` errors (including retry-backoff deadline timeouts), non-transient `client`-category, canceled, status `>= 600`, and non-timeout `net.Error` values outside `*net.OpError`/`*net.DNSError` (such as malformed `*url.Error`), typed-nil `*SDKError` values, and `ServerStatusDeleting` retention MUST all be classified and handled without regression

### Requirement: Container and devcontainer Go version alignment
The provider build container (`Dockerfile`) and development container configuration (`.devcontainer/devcontainer.json` and `.devcontainer/Dockerfile`) SHALL consistently target Go `1.26.10`, with pinned Go `1.26`-compatible development tools (`dlv`, `staticcheck`, `gopls`, `goimports`, and `golangci-lint` `v1.64.8`) retaining `golangci-lint` v1 compatibility.

#### Scenario: Provider Dockerfile and devcontainer target Go 1.26.10
- **WHEN** `Dockerfile`, `.devcontainer/devcontainer.json`, and `.devcontainer/Dockerfile` are inspected
- **THEN** `Dockerfile` MUST use `golang:1.26.10-alpine` as the builder image, and both `build.args.GO_VER` in `.devcontainer/devcontainer.json` and `ARG GO_VER` in `.devcontainer/Dockerfile` MUST be set to `1.26.10`

#### Scenario: Pinned devcontainer Go tools build and run under Go 1.26.10
- **WHEN** the pinned `dlv`, `staticcheck`, `gopls`, `goimports`, and `golangci-lint` (`v1.64.8`) versions from `.devcontainer/Dockerfile` are installed under Go `1.26.10`
- **THEN** each tool MUST compile without error and pass an executable version or help smoke check

### Requirement: CI linting and offline verification under Go 1.26.10
Both local `make lint` and `.github/workflows/test.yml` SHALL run `golangci-lint` v1 (`v1.64.8`) compiled with Go `1.26.10` against `.golangci.yml` without prebuilt Go-version mismatch errors, and the CI `offline-test` job SHALL execute offline tests across `./internal/provider/...`, `./internal/vps/...`, `./internal/modifiers/...`, and `./internal/validators/...`.

#### Scenario: Local linting passes with golangci-lint v1 built with Go 1.26.10
- **WHEN** `golangci-lint --version` confirms `v1.64.8` built with Go `1.26.10` and `make lint` is executed
- **THEN** `golangci-lint` MUST parse `.golangci.yml` without v1/v2 schema or Go-version mismatch errors and report zero lint issues

#### Scenario: CI workflow builds golangci-lint v1.64.8 with the go.mod toolchain
- **WHEN** `.github/workflows/test.yml` runs the `build` job with Go installed from `go-version-file: 'go.mod'` (`1.26.10`)
- **THEN** the workflow MUST install `github.com/golangci/golangci-lint/cmd/golangci-lint@v1.64.8` using that Go `1.26.10` toolchain (rather than downloading a prebuilt Go `1.23`/`1.24` binary) and execute `golangci-lint run` cleanly

#### Scenario: CI offline test job covers provider offline tests under Go 1.26.10
- **WHEN** `.github/workflows/test.yml` runs the `offline-test` job with Go `1.26.10`
- **THEN** the job MUST run `go test -v -race -count=1 ./internal/provider/... ./internal/vps/... ./internal/modifiers/... ./internal/validators/...` so provider configuration/schema/SDK-init unit tests execute offline alongside VPS, modifier, and validator tests

### Requirement: Prerequisite and devcontainer upgrade documentation
Repository developer documentation (`README.md`) SHALL state Go `>= 1.26.10` as the required Go version and document persistent `/go` volume migration steps for existing devcontainer users.

#### Scenario: README documents Go 1.26.10 prerequisite and devcontainer volume migration
- **WHEN** a developer reads `README.md`
- **THEN** the Requirements section MUST specify `Go >= 1.26.10` and include upgrade instructions explaining how existing devcontainer users recreate the `vscocde-golang-devcontainer` volume or reinstall the pinned Go tools into `/go` and verify tool versions
