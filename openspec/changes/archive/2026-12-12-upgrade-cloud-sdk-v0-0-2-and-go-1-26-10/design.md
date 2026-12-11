# Design

## Context

See `proposal.md` for motivation and scope. Current repository state observed during codebase inspection:

- `go.mod` declares `go 1.22.4` and depends on `github.com/Zillaforge/cloud-sdk v0.0.0-20260814095014-b194801149cb` alongside Terraform Plugin Framework `v1.14.1` and `terraform-plugin-testing v1.11.0`.
- `tools/go.mod` declares `go 1.22.4` for `copywrite v0.21.0` and `terraform-plugin-docs v0.19.4` (invoked via `make generate` -> `cd tools; go generate ./...`).
- `github.com/Zillaforge/cloud-sdk v0.0.2` (tag on commit `97f78eda5d55ded5f205d20ae46eac1a2acf6e95`) declares `go 1.26.10` and adds:
  - Top-level error predicates: `cloudsdk.IsNotFound`, `cloudsdk.IsConflict`, `cloudsdk.IsAuthError`, `cloudsdk.IsTransientError` (with typed-nil `*SDKError` safety, `"client"` category handling, `*net.OpError`/`*net.DNSError` support, and non-timeout `*url.Error` exclusion).
  - Status-only wildcard `SDKError.Is` matching and typed-nil safety on `Error()`/`Unwrap()`/`Is()`.
  - `internal/http/client.go` retry-backoff `context.DeadlineExceeded` -> `NewTimeoutError` (`Meta["category"] == "timeout"`) and permanent `Meta["category"] == "client"` on marshal/request construction failures.
  - `servermodels.ServerStatusDeleting` (`"DELETING"`).
  - Hardened `vpscore.WaitForServerDeleted(ctx, client *servers.Client, serverID string, opts ...waiter.Option) error` (note: `waiter.Option` lives in `github.com/Zillaforge/cloud-sdk/internal/waiter`, which external modules cannot import).
- Container, devcontainer, CI, and doc files currently reference older Go/tool versions:
  - `Dockerfile`: `FROM golang:1.22.4-alpine AS builder`
  - `.devcontainer/Dockerfile`: `ARG GO_VER=1.24.3`, `dlv@v1.25.2`, `staticcheck@v0.4.7`, `gopls@v0.15.3`, `goimports@v0.30.0`, `golangci-lint@v1.63.4`
  - `.devcontainer/devcontainer.json`: `"GO_VER": "1.22.4"` and persistent volume mount `source=vscocde-golang-devcontainer,target=/go,type=volume`
  - `.github/workflows/test.yml`: uses `go-version-file: 'go.mod'` (already dynamic) in all jobs, **except** the `Run linters` step uses `golangci/golangci-lint-action@v6.5.2` with `version: v1.63.4` (which downloads a prebuilt binary compiled with Go `1.23`, or Go `1.24` even for `v1.64.8`, both of which fail to analyze a `go 1.26.10` module).
  - `.github/workflows/release.yml`: already uses `go-version-file: 'go.mod'` and requires no edit.
  - `.golangci.yml`: golangci-lint v1 format (`copyloopvar`, `durationcheck`, `errcheck`, `forcetypeassert`, `godot`, `ineffassign`, `makezero`, `misspell`, `nilerr`, `predeclared`, `staticcheck`, `unconvert`, `unparam`, `unused`, `usetesting`). Local `golangci-lint v1.64.8` built with Go `1.26.10` already passes cleanly on the repository.
  - `README.md`: lists `Go >= 1.24`.
- Provider code currently duplicates SDK error classification in `internal/vps/helper/errors.go`, uses raw `"DELETING"` / `servermodels.ServerStatus("DELETING")` literals in `internal/vps/resource/server_resource.go`, `internal/vps/helper/server_test.go`, and `internal/vps/resource/drift_test.go`, and uses `helper.WaitForServerDeleted` / `WaitForServerDeletedWithInterval` (with injectable `helper.ServerDeletePollInterval` for fast `TestDriftLoopback_P6_WaitForServerDeleted` tests and narrow `Get` interface for unit tests).

## Goals / Non-Goals

**Goals:**
- Upgrade `go.mod` and `tools/go.mod` to `go 1.26.10`, and bump `github.com/Zillaforge/cloud-sdk` to `v0.0.2`.
- Delegate `internal/vps/helper/errors.go` predicates directly to `cloudsdk.IsNotFound`, `cloudsdk.IsConflict`, `cloudsdk.IsAuthError`, and `cloudsdk.IsTransientError`, and adopt `servermodels.ServerStatusDeleting`.
- Keep all Go container, devcontainer, CI linting, and documentation references aligned on Go `1.26.10` and `golangci-lint` v1 (`v1.64.8` built with Go `1.26.10`).
- Verify zero build, vet, lint, doc-generation, unit-test, or Terraform loopback-test regressions under Go `1.26.10`.

**Non-Goals:**
- Running Go `1.26` `go fix ./...` stylistic modernization across existing `.go` files (explicitly out of scope to keep the diff focused and reviewable).
- Migrating `.golangci.yml` to `golangci-lint` v2.
- Upgrading unrelated Terraform Plugin Framework / Go dependencies beyond what `go mod tidy` requires for `cloud-sdk v0.0.2` and `go 1.26.10`.
- Replacing `helper.WaitForServerDeleted` with `vpscore.WaitForServerDeleted` while `cloud-sdk`'s `waiter.Option` remains in `internal/waiter` (see Decision 3).
- Modifying historical archived OpenSpec/spec-kit files (`openspec/changes/archive/**`, `.github/agents/copilot-instructions.md`, `CHANGELOG.md` past entries).

## Decisions

### 1. Delegate `internal/vps/helper/errors.go` to `cloud-sdk v0.0.2` predicates via thin wrappers
- **Decision**: Keep the four exported helper functions in `internal/vps/helper/errors.go` (`IsNotFound`, `IsConflict`, `IsAuthError`, `IsTransientError`), delegating each directly to `cloudsdk.IsNotFound`, `cloudsdk.IsConflict`, `cloudsdk.IsAuthError`, and `cloudsdk.IsTransientError`. Expand `internal/vps/helper/errors_test.go` to cover `cloud-sdk v0.0.2` edge cases (typed-nil `*cloudsdk.SDKError`, `Meta["category"] == "client"`, non-timeout `net.Error` values outside `*net.OpError`/`*net.DNSError` such as malformed `*url.Error`, transient `*net.OpError`/`*net.DNSError`, HTTP status `>= 600`, and retry-backoff `NewTimeoutError(context.DeadlineExceeded)`).
- **Deliberate behavioral refinements vs. the prior local helper**:
  - **Non-timeout `net.Error` values outside `*net.OpError`/`*net.DNSError`**: The previous `helper.IsTransientError` returned `true` for any non-SDK `net.Error` (even when `Timeout() == false` and not `*net.OpError`/`*net.DNSError`, such as malformed `*url.Error`). `cloudsdk.IsTransientError` requires `netErr.Timeout() == true`, `*net.OpError`, or `*net.DNSError`, so non-timeout `net.Error` values that do not wrap `*net.OpError` or `*net.DNSError` now classify as non-transient and fail fast during delete polling, while `*net.OpError` and `*net.DNSError` remain transient.
  - **HTTP status codes `>= 600`**: The previous `helper.IsTransientError` checked `sdkErr.StatusCode >= 500` (matching status codes `>= 600`). `cloudsdk.IsTransientError` restricts transient HTTP server errors strictly to `500 <= StatusCode <= 599` (plus `429`), so status codes `>= 600` now classify as non-transient and fail fast.
  - **SDK HTTP retry-backoff deadline expiration & client-category errors**: In `cloud-sdk v0.0.2`, `context.DeadlineExceeded` during HTTP retry backoff returns `NewTimeoutError` (`Meta["category"] == "timeout"`, transient) instead of `NewCanceledError` (`Meta["category"] == "canceled"`, non-transient), and request-marshaling/construction failures populate `Meta["category"] == "client"` (explicitly non-transient).
  - **Typed-nil `*cloudsdk.SDKError` safety**: `cloudsdk.Is*` predicates return `false` safely without panicking on typed-nil `*SDKError` values.
- **Rationale**: Eliminates ~80 lines of duplicated error-inspection logic, adopts strictly safer single-source-of-truth classification from `cloud-sdk v0.0.2`, and avoids noisy call-site churn across `internal/vps/resource/*` and `internal/vps/helper/*` where all existing callers already import `helper`.
- **Alternatives considered**: Deleting `internal/vps/helper/errors.go` and rewriting every resource/helper caller to import `cloudsdk` directly — rejected because thin delegation achieves single-source-of-truth classification with minimal diff and preserves `internal/vps/helper` unit test coverage of the provider's error contract.

### 2. Adopt `servermodels.ServerStatusDeleting` in resource and test code
- **Decision**: Replace the raw `"DELETING"` literal in `internal/vps/resource/server_resource.go` (`strings.EqualFold(string(serverRes.Server.Status), string(servermodels.ServerStatusDeleting))`) and `servermodels.ServerStatus("DELETING")` casts in `internal/vps/helper/server_test.go` and `internal/vps/resource/drift_test.go` with `servermodels.ServerStatusDeleting`.
- **Rationale**: Eliminates magic strings now that `cloud-sdk v0.0.2` exports `ServerStatusDeleting` alongside `ServerStatusDeleted` and `ServerStatusBuild`.
- **Alternatives considered**: Leaving raw `"DELETING"` strings — rejected since using the typed SDK constant prevents typo drift and matches adjacent `servermodels.ServerStatusDeleted` / `servermodels.ServerStatusBuild` usage.

### 3. Retain `helper.WaitForServerDeleted` with stale-transient-error cleanup rather than calling `vpscore.WaitForServerDeleted` directly
- **Decision**: Keep `helper.WaitForServerDeleted` and `helper.WaitForServerDeletedWithInterval` in `internal/vps/helper/server.go` (now backed by `cloudsdk.IsNotFound` and `cloudsdk.IsTransientError` via `helper.Is*`), reset `lastErr = nil` when `client.Get` returns HTTP `200` (`err == nil`) so a recovered transient error is not reported if a later timeout occurs—aligning its timeout diagnostics with `cloud-sdk v0.0.2`—and add delete-polling tests in `internal/vps/helper/server_test.go` exercising the delegated behavioral changes (`503 -> 200 -> timeout` clearing stale `lastErr`, fail-fast on non-timeout `net.Error` values outside `*net.OpError`/`*net.DNSError` such as malformed `*url.Error`, HTTP `StatusCode >= 600`, and `Meta["category"] == "client"`, plus retry/timeout behavior on `*net.OpError`/`*net.DNSError` and SDK `NewTimeoutError(context.DeadlineExceeded)` from retry-backoff deadlines).
- **Rationale**: `cloud-sdk v0.0.2`'s `vpscore.WaitForServerDeleted` takes `opts ...waiter.Option` where `waiter` is an `internal/` package (`github.com/Zillaforge/cloud-sdk/internal/waiter`). External Go modules cannot import `internal/waiter` to configure polling intervals, locking external callers to a 3-second initial interval with 1.5x exponential backoff and requiring concrete `*servers.Client`. Retaining `helper.WaitForServerDeletedWithInterval` preserves fast, deterministic 20ms loopback testing in `TestDriftLoopback_P6_WaitForServerDeleted`, narrow interface unit testing in `internal/vps/helper/server_test.go`, and existing `timeout waiting for server ...` diagnostic wording.
- **Alternatives considered**: Switching `ServerResource.Delete` directly to `vpscore.WaitForServerDeleted` — rejected because it would force multi-second sleeps (~15–20s per test) in `P6` loopback tests, break the `120ms` delete-timeout loopback test's multi-poll verification, and drop `stubServerGetClient` unit testability until/unless `cloud-sdk` exports a public poll-interval option in a future release.

### 4. Upgrade both `go.mod` and `tools/go.mod` to `go 1.26.10` without `godebug` overrides
- **Decision**: Set `go 1.26.10` in both `go.mod` and `tools/go.mod` (running `go mod tidy` and `go mod verify` in each, and verifying `make generate` produces no unintended diff). Do not add legacy `godebug` directives.
- **Rationale**: Both modules are built/executed with the same Go `1.26.10` toolchain installed by `actions/setup-go` (`go-version-file: 'go.mod'`) and the devcontainer. Inspecting provider stdlib usage confirms compatibility with Go `1.23`–`1.26` defaults (e.g., `time.NewTicker` + `defer ticker.Stop()` in `internal/vps/helper/server.go` is safe under unbuffered Go `1.23+` timer channels).
- **Alternatives considered**: Leaving `tools/go.mod` on `go 1.22.4` — rejected to avoid version skew between the two Go modules in the same repository.

### 5. Build `golangci-lint@v1.64.8` from source with Go `1.26.10` in CI and devcontainer (retaining v1 config)
- **Decision**:
  - Retain `.golangci.yml` in v1 format and `GNUmakefile` `lint` target (`golangci-lint cache clean && golangci-lint run`).
  - Update `.devcontainer/Dockerfile` (`ARG GO_VER=1.26.10`) and `.devcontainer/devcontainer.json` (`"GO_VER": "1.26.10"`) with the Go `1.26`-verified pinned tool set matching `cloud-sdk`:
    - `github.com/go-delve/delve/cmd/dlv@v1.27.2`
    - `honnef.co/go/tools/cmd/staticcheck@v0.8.2`
    - `golang.org/x/tools/gopls@v0.23.0`
    - `golang.org/x/tools/cmd/goimports@v0.54.0`
    - `github.com/golangci/golangci-lint/cmd/golangci-lint@v1.64.8`
  - Update `Dockerfile` builder stage to `FROM golang:1.26.10-alpine AS builder`.
  - Update `.github/workflows/test.yml`:
    - In the `build` job, replace `golangci/golangci-lint-action@v6.5.2` (`version: v1.63.4`) with `go install github.com/golangci/golangci-lint/cmd/golangci-lint@v1.64.8` followed by `"$(go env GOPATH)/bin/golangci-lint" --version` and `"$(go env GOPATH)/bin/golangci-lint" run` (using the Go `1.26.10` already set up via `actions/setup-go` + `cache: true`).
    - In the `offline-test` job, include `./internal/provider/...` (`go test -v -race -count=1 ./internal/provider/... ./internal/vps/... ./internal/modifiers/... ./internal/validators/...`) so offline provider configuration/schema/SDK-initialization unit tests run in CI without requiring `TF_ACC=1` (note: `./internal/vrm/data/...` tests are `TF_ACC`-gated acceptance tests; VRM package compilation and static analysis remain covered by `go build -v ./...`, `go vet ./...`, and `golangci-lint run`).
- **Rationale**: `golangci/golangci-lint-action@v6.5.2` downloads prebuilt GitHub release binaries (`v1.63.4` built with Go `1.23`, `v1.64.8` built with Go `1.24`). Running a Go `1.24`-built `golangci-lint` against a `go 1.26.10` module fails immediately with a Go-version mismatch error. Installing `@v1.64.8` via `go install` under the workflow's Go `1.26.10` toolchain guarantees CI runs the exact same Go `1.26.10`-built `golangci-lint v1.64.8` binary as the devcontainer and local environment, with zero `.golangci.yml` v2 migration churn.
- **Alternatives considered**:
  - Bumping `version` to `v1.64.8` inside `golangci/golangci-lint-action@v6.5.2` — rejected because the prebuilt `v1.64.8` release binary was compiled with Go `1.24` and rejects `go 1.26.10`.
  - Migrating to `golangci-lint` v2 and `golangci/golangci-lint-action@v7+` — rejected to stay aligned with `cloud-sdk` and local devcontainer `v1.64.8` without rewriting `.golangci.yml` schema.

### 6. Update `README.md` prerequisites and devcontainer `/go` volume migration guidance
- **Decision**: Update `README.md` Requirements from `Go >= 1.24` to `Go >= 1.26.10`, and add a short devcontainer upgrade note documenting how existing developers either remove/recreate the `vscocde-golang-devcontainer` volume before starting the rebuilt container or reinstall the pinned Go tools into `/go`, then verify installed tool versions.
- **Rationale**: `.devcontainer/devcontainer.json` mounts `source=vscocde-golang-devcontainer,target=/go,type=volume`, which masks `/go/bin` from a rebuilt image; documenting the migration prevents stale Go `1.22`-era binaries from causing opaque tool failures.

## Risks / Trade-offs

- **[Breaking minimum Go version for source contributors/CI]** Developers or downstream builds with Go `< 1.26.10` will fail to build unless they upgrade Go or allow `GOTOOLCHAIN=auto`. → Document clearly in `README.md` and release/PR notes; CI workflows already read `go-version-file: 'go.mod'`.
- **[CI lint step compiles `golangci-lint@v1.64.8` from source]** Replacing the prebuilt action adds a one-time Go compile (~15–30s on cold cache, faster with `actions/setup-go` `cache: true` caching the Go build cache). → Acceptable trade-off to stay on `golangci-lint` v1 with Go `1.26.10`; `build` job `timeout-minutes: 5` has ample headroom.
- **[Persistent `/go` Docker volume masks rebuilt devcontainer tools]** Existing devcontainer users with an already-populated `vscocde-golang-devcontainer` volume will continue invoking stale binaries in `/go/bin` after rebuilding. → Document `docker volume rm vscocde-golang-devcontainer` (or in-container `go install` of the pinned tools) and version verification commands in `README.md`.
- **[`tools/go.mod` indirect dependency churn on `go mod tidy`]** Running `go mod tidy` under Go `1.26.10` on `tools/go.mod` could adjust `tools/go.sum` or expose incompatibility in `copywrite v0.21.0` / `terraform-plugin-docs v0.19.4`. → Explicitly verify `cd tools && go mod verify` and `make generate` produces zero unexpected diffs in `docs/` and `examples/`.
- **[`golangci-lint` v1 maintenance ceiling]** `v1.64.8` is the final v1 release and may eventually lag behind Go `1.27+` syntax. → Verified clean under Go `1.26.10`; migrating to v2 can be handled as a separate future change if needed.

## Migration Plan

1. Update `go.mod` (`go 1.26.10` and `github.com/Zillaforge/cloud-sdk v0.0.2`), run `go mod tidy` and `go mod verify`; update `tools/go.mod` (`go 1.26.10`), run `cd tools && go mod tidy && go mod verify`.
2. Update `internal/vps/helper/errors.go` to delegate to `cloudsdk.Is*`, expand `internal/vps/helper/errors_test.go`, update `internal/vps/helper/server.go` (`lastErr = nil` on HTTP `200`) and `internal/vps/helper/server_test.go`, and adopt `servermodels.ServerStatusDeleting` in `internal/vps/resource/server_resource.go` and `internal/vps/resource/drift_test.go`.
3. Update `Dockerfile`, `.devcontainer/Dockerfile`, `.devcontainer/devcontainer.json`, `.github/workflows/test.yml`, and `README.md`.
4. Verify pinned devcontainer Go tools build and smoke-test cleanly under Go `1.26.10` (via `docker build` if Docker daemon is reachable, or isolated `GOPATH`/`GOBIN` `go install` + version checks).
5. Run full local verification: `golangci-lint --version`, `make fmt`, `make lint`, `go build -v ./...`, `go vet ./...`, `go test -v -race -count=1 ./internal/provider/... ./internal/vps/... ./internal/modifiers/... ./internal/validators/...`, and `make generate` (confirming `git diff` on `docs/` and `examples/` is clean).
6. **Rollback**: Revert the commit (`git revert`) to restore `go 1.22.4`, `cloud-sdk v0.0.0-20260814095014-b194801149cb`, and the previous container/CI/helper files if an unforeseen compatibility blocker arises.
