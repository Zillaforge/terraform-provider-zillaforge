# Proposal

## Why

`github.com/Zillaforge/cloud-sdk` has been released as `v0.0.2`, raising its minimum Go toolchain requirement from `1.22.4` to `1.26.10` and exporting the structured error-classification predicates (`IsNotFound`, `IsConflict`, `IsAuthError`, `IsTransientError`), hardened HTTP client error categorization (`timeout` during retry backoff and `client` category for request/marshaling errors), `ServerStatusDeleting`, and hardened `WaitForServerDeleted` semantics. `terraform-provider-zillaforge` currently pins an older pre-release pseudo-version (`v0.0.0-20260814095014-b194801149cb`) and targets Go `1.22.4` across `go.mod`, `tools/go.mod`, `Dockerfile`, `.devcontainer/`, CI linting, and docs, so updating both the `cloud-sdk` dependency and the Go toolchain together keeps the provider on a tagged SDK release and removes duplicated SDK error-classification logic.

## What Changes

- **BREAKING (minimum Go version for source builds/development)**: Upgrade the Go toolchain directive from `go 1.22.4` to `go 1.26.10` in both `go.mod` and `tools/go.mod`.
- Upgrade `github.com/Zillaforge/cloud-sdk` in `go.mod` from `v0.0.0-20260814095014-b194801149cb` to tagged release `v0.0.2` and refresh `go.sum` via `go mod tidy` / `go mod verify`.
- Delegate provider error-classification helpers (`IsNotFound`, `IsConflict`, `IsAuthError`, `IsTransientError`) in `internal/vps/helper/errors.go` directly to `cloud-sdk` v0.0.2's `cloudsdk.IsNotFound`, `cloudsdk.IsConflict`, `cloudsdk.IsAuthError`, and `cloudsdk.IsTransientError`, and replace hardcoded `"DELETING"` server status literals with `servermodels.ServerStatusDeleting` in provider code and tests.
- Align container, devcontainer, CI, and documentation toolchains with Go `1.26.10`:
  - Update builder image in `Dockerfile` from `golang:1.22.4-alpine` to `golang:1.26.10-alpine`.
  - Update `.devcontainer/Dockerfile` (`ARG GO_VER=1.26.10` and Go `1.26`-compatible pinned tool versions for `dlv`, `staticcheck`, `gopls`, `goimports`, and `golangci-lint@v1.64.8`) and `.devcontainer/devcontainer.json` (`"GO_VER": "1.26.10"`).
  - Update `.github/workflows/test.yml` so `build` installs `golangci-lint` v1 (`v1.64.8`) from source with Go `1.26.10` (avoiding prebuilt Go `1.23`/`1.24` binaries from `golangci-lint-action` that fail against `go 1.26.10`) while preserving `.golangci.yml` v1 configuration, and `offline-test` also runs `./internal/provider/...` offline tests alongside `./internal/vps/...`, `./internal/modifiers/...`, and `./internal/validators/...`.
  - Update `README.md` Go requirement to `>= 1.26.10` and document the persistent `/go` Docker volume migration steps for existing devcontainer users.

## Capabilities

### New Capabilities
- `go-toolchain`: Defines the provider's minimum Go `1.26.10` toolchain contract across Go modules (`go.mod`, `tools/go.mod`), container/devcontainer builds, CI linting with `golangci-lint` v1, developer prerequisites, and the tagged `github.com/Zillaforge/cloud-sdk` `v0.0.2` dependency alignment.

### Modified Capabilities
<!-- None: existing provider resource/data-source spec requirements (including `managed-resource-drift-handling` and `006-server-resource`) remain satisfied; edge-case transient classification and delete-polling diagnostic refinements are documented under Impact and design.md. -->

## Impact

- **Go Modules & Dependencies**: `go.mod`, `go.sum`, `tools/go.mod`, `tools/go.sum` (only if changed by `go mod tidy`).
- **Provider Code & Tests**: `internal/vps/helper/errors.go`, `internal/vps/helper/errors_test.go`, `internal/vps/helper/server.go`, `internal/vps/helper/server_test.go`, `internal/vps/resource/server_resource.go`, `internal/vps/resource/drift_test.go`.
- **Container, Devcontainer & CI**: `Dockerfile`, `.devcontainer/Dockerfile`, `.devcontainer/devcontainer.json`, `.github/workflows/test.yml` (`.github/workflows/release.yml` already uses `go-version-file: 'go.mod'`).
- **Documentation**: `README.md` (no Terraform provider schema or generated `docs/` changes expected; verified with `make generate`).
- **Compatibility**: No Terraform schema or wire-format breaking changes. Deliberate edge-case runtime refinements come from delegating error classification to `cloud-sdk v0.0.2` and aligning delete-polling diagnostics: non-timeout `net.Error` values that do not wrap `*net.OpError` or `*net.DNSError` (such as malformed `*url.Error` parse failures) and HTTP status codes `>= 600` now fail fast as non-transient instead of retrying (while `*net.OpError` and `*net.DNSError` remain transient); `context.DeadlineExceeded` during SDK HTTP retry backoff is now classified as `"timeout"` (transient) instead of `"canceled"`; request-marshaling/construction failures carry `Meta["category"] == "client"` (non-transient); typed-nil `*SDKError` values return `false` without panicking; and `WaitForServerDeletedWithInterval` clears stale `lastErr` after a subsequent HTTP `200` poll. Developers and CI runners building from source must use Go `1.26.10` or later.
