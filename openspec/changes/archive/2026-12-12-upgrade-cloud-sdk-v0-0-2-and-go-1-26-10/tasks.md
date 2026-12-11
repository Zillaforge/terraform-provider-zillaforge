# Tasks

## 1. Go Modules & `cloud-sdk v0.0.2` Upgrade

- [x] 1.1 Update `go.mod` to declare `go 1.26.10` and require `github.com/Zillaforge/cloud-sdk v0.0.2`, run `go mod tidy` and `go mod verify`, and verify `go list -m github.com/Zillaforge/cloud-sdk` reports `v0.0.2` and `go build -v ./...` succeeds.
- [x] 1.2 Update `tools/go.mod` to declare `go 1.26.10`, run `cd tools && go mod tidy && go mod verify`, and verify `make generate` runs cleanly with zero unexpected diffs in `docs/` or `examples/`.

## 2. Adopt `cloud-sdk v0.0.2` Error Classification & Server Status Alignment

- [x] 2.1 Refactor `internal/vps/helper/errors.go` so `IsNotFound`, `IsConflict`, `IsAuthError`, and `IsTransientError` delegate directly to `cloudsdk.IsNotFound`, `cloudsdk.IsConflict`, `cloudsdk.IsAuthError`, and `cloudsdk.IsTransientError`; add edge-case tests in `internal/vps/helper/errors_test.go` (typed-nil `*cloudsdk.SDKError`, `Meta["category"] == "client"`, non-timeout `net.Error` values outside `*net.OpError`/`*net.DNSError` such as malformed `*url.Error`, HTTP status `>= 600`, and transient `*net.OpError`/`*net.DNSError`) and verify `go test -v -race -count=1 ./internal/vps/helper/...` passes.
- [x] 2.2 Clear stale `lastErr = nil` on HTTP `200` (`err == nil`) polls in `internal/vps/helper/server.go` (`WaitForServerDeletedWithInterval`), replace `servermodels.ServerStatus("DELETING")` with `servermodels.ServerStatusDeleting` in `internal/vps/helper/server_test.go`, add delete-polling unit tests covering the delegated `cloud-sdk v0.0.2` behavior changes (`503 -> 200 -> timeout` clearing stale `lastErr`, immediate failure on non-timeout `net.Error` values outside `*net.OpError`/`*net.DNSError` such as malformed `*url.Error`, HTTP status `>= 600`, and `Meta["category"] == "client"`, plus retry/timeout handling for `*net.OpError`/`*net.DNSError` and `cloudsdk.NewTimeoutError(context.DeadlineExceeded)` from retry-backoff deadlines), and verify `go test -v -race -count=1 ./internal/vps/helper/...` passes.
- [x] 2.3 Replace raw `"DELETING"` / `servermodels.ServerStatus("DELETING")` literals with `servermodels.ServerStatusDeleting` in `internal/vps/resource/server_resource.go` and `internal/vps/resource/drift_test.go`, and verify `go test -v -race -count=1 ./internal/vps/resource/...` passes.

## 3. Container, Devcontainer, CI Linting, and Documentation Alignment

- [x] 3.1 Update `Dockerfile` builder stage from `golang:1.22.4-alpine` to `golang:1.26.10-alpine`, and verify `Dockerfile` syntax/stage consistency (and `docker build` if Docker daemon is available).
- [x] 3.2 Update `.devcontainer/devcontainer.json` (`"GO_VER": "1.26.10"`) and `.devcontainer/Dockerfile` (`ARG GO_VER=1.26.10` and pinned Go `1.26`-compatible tool versions: `dlv@v1.27.2`, `staticcheck@v0.8.2`, `gopls@v0.23.0`, `goimports@v0.54.0`, `golangci-lint@v1.64.8`), and verify all five pinned Go tools build and pass `--version`/`-version`/`-h` smoke checks under Go `1.26.10` (via `docker build --build-arg GO_VER=1.26.10 .devcontainer` or an isolated `GOPATH`/`GOBIN` install).
- [x] 3.3 Update `.github/workflows/test.yml` so the `build` job installs `github.com/golangci/golangci-lint/cmd/golangci-lint@v1.64.8` using the `go.mod` Go `1.26.10` toolchain and runs `golangci-lint --version` and `golangci-lint run` (removing the prebuilt `golangci-lint-action` `v1.63.4` step), and the `offline-test` job runs `go test -v -race -count=1 ./internal/provider/... ./internal/vps/... ./internal/modifiers/... ./internal/validators/...`; verify `.golangci.yml` parses cleanly, `golangci-lint run` exits `0`, and the exact CI `offline-test` command passes locally.
- [x] 3.4 Update `README.md` Requirements to specify `Go >= 1.26.10` and add a devcontainer upgrade note covering recreating `vscocde-golang-devcontainer` or reinstalling the pinned Go tools into `/go` plus version verification commands; verify the documented verification commands execute cleanly in the Go `1.26.10` environment.

## 4. End-to-End Integration Verification

- [x] 4.1 Run full verification suite under Go `1.26.10`: confirm `go version` (`go1.26.10`) and `golangci-lint --version` (`v1.64.8` built with `go1.26.10`), then verify `make fmt`, `make lint`, `go build -v ./...`, `go vet ./...`, `go test -v -race -count=1 ./internal/provider/... ./internal/vps/... ./internal/modifiers/... ./internal/validators/...`, and `make generate` all pass with clean `git diff` on generated `docs/` and `examples/`.
