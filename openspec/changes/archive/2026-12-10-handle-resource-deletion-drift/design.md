# Design

## Context

See `proposal.md` for motivation and scope. `terraform-provider-zillaforge` `0.0.1-alpha` (commit `08e6fd8`) depends on `github.com/Zillaforge/cloud-sdk` `v0.0.0-20260814095014-b194801149cb`. Inspection of `cloud-sdk` confirms that:
- `cloudsdk.SDKError` (re-exported from `internal/types.SDKError`) already carries structured `StatusCode`, `ErrorCode`, `Meta`, and `Cause` fields for both JSON `vpserr.ErrResponse` bodies (including VPS `errorCode: 15000001`) and non-JSON error responses (`NewHTTPError`).
- For client-side errors (`StatusCode == 0`), `cloud-sdk` distinguishes transient network/timeout errors (`Meta["category"] == "network"` or `"timeout"`) and cancellation (`Meta["category"] == "canceled"`) from permanent request-construction/marshaling errors (`Meta == nil`, e.g., `internal/http/client.go:108,116`).
- All VPS resource and sub-resource clients (`servers`, `servers/nics`, `floatingips`, `keypairs`, `securitygroups`) wrap errors with `fmt.Errorf("...: %w", err)`, preserving the `*cloudsdk.SDKError` chain for `errors.As`.
- `cloud-sdk`'s HTTP retry strategy only retries `GET`/`HEAD` on `429`/`502`/`503`/`504` (1 initial request + up to 3 retries = 4 total HTTP attempts), never retrying `404`, `401`, `403`, `409`, or mutating requests.
- `floatingips.FloatingIP` already exposes `DeviceType`, `DeviceID`, `PortID`, and `Status`.

All existing resource tests in `internal/vps/resource/*_test.go` are live acceptance tests gated on `provider.TestAccPreCheck`, and `.github/workflows/test.yml` currently only executes `go test -v -cover ./internal/provider/`.

## Goals / Non-Goals

**Goals:**
- Enforce a single, structured error-classification layer (`internal/vps/helper/errors.go`) across all four managed resources and server helpers so `404` drift is never confused with `400`/`401`/`403`/`409`/`5xx`/network/client errors.
- Make `Read` and `Delete` drift-safe across `zillaforge_server`, `zillaforge_floating_ip`, `zillaforge_keypair`, and `zillaforge_security_group`, while protecting external VM floating IP attachments (within upstream VPS non-atomic API bounds) and prior Terraform state.
- Eliminate silent `network_attachment` state wiping during `ServerResource.Read` and define safe state preservation for async `Create` (`wait_for_active = false`).
- Keep `zillaforge_server` wire mapping 100% backwards-compatible with APS's `provider_request_capture.mjs` while correcting misleading schema descriptions and usage examples (`examples/resources/zillaforge_server/resource.tf` -> `docs/resources/server.md`).
- Verify APS handoff cases `P1`–`P6`, `ImportState` `404`, and `wait_for_active = false` through real Terraform CLI / `terraform-plugin-testing` loopback HTTP tests in CI (`go test -race ./...`).

**Non-Goals:**
- Modifying `github.com/Zillaforge/cloud-sdk` or bumping `go.mod` in this change.
- Changing data-source error semantics (`internal/vps/data/*`, `internal/vrm/data/*`) or `ImportState` missing-target errors.
- Changing `zillaforge_server` request encoding for `keypair`, `password`, or `user_data`.
- Adding atomic conditional disassociation to upstream VPS APIs (documented as an explicit TOCTOU concurrency boundary).
- Editing files inside `/workspaces/appplaygroundservice` (APS Phase 2 handback runs after `v0.0.2-alpha` is published).

## Decisions

### 1. Keep `cloud-sdk` unchanged and classify errors precisely via `errors.As` in `internal/vps/helper/errors.go`
- **Choice**: Add `IsNotFound(err)`, `IsConflict(err)`, `IsAuthError(err)`, and `IsTransientError(err)` in `internal/vps/helper/errors.go` using `var sdkErr *cloudsdk.SDKError; if errors.As(err, &sdkErr)`.
  - `IsNotFound(err)`: returns `true` iff `errors.As(err, &sdkErr)` succeeds and `sdkErr.StatusCode == http.StatusNotFound` (covers both VPS `404` with `errorCode: 15000001` and plain HTTP `404` responses without `errorCode`).
  - `IsConflict(err)`: `sdkErr.StatusCode == http.StatusConflict`.
  - `IsAuthError(err)`: `sdkErr.StatusCode == http.StatusUnauthorized || sdkErr.StatusCode == http.StatusForbidden`.
  - `IsTransientError(err)`: returns `false` if `errors.Is(err, context.Canceled)`. When `errors.As(err, &sdkErr)`:
    - `sdkErr.StatusCode >= 500 || sdkErr.StatusCode == http.StatusTooManyRequests` -> `true`.
    - `sdkErr.StatusCode == 0`: inspect `sdkErr.Meta["category"]` (string): return `true` **only** when category is `"network"` or `"timeout"` (or `errors.Is(sdkErr.Cause, context.DeadlineExceeded)` / `net.Error` timeout); return `false` for `"canceled"` and for `Meta == nil` / unrecognized categories (so request-marshaling or `http.NewRequestWithContext` errors fail fast instead of retrying until timeout).
    - Non-`SDKError` fallback: check `net.Error` (transient) while treating `context.Canceled` and arbitrary errors as non-transient.
- **Why not `errors.Is(err, &cloudsdk.SDKError{StatusCode: 404})`**: `cloud-sdk`'s `SDKError.Is` requires exact equality on both `StatusCode` and `ErrorCode`. When VPS returns `errorCode: 15000001`, comparing against a target with `ErrorCode: 0` returns `false`. Using `errors.As` avoids this pitfall completely.
- **Alternative considered**: Adding `cloudsdk.IsNotFound` and `ServerStatusDeleting` in `cloud-sdk` first and bumping `go.mod`. Deferred because `cloud-sdk` already exposes all required structured fields (`StatusCode`, `ErrorCode`, `Meta["category"]`, `Cause`); keeping this release single-repo avoids a two-repo release sequence and causes zero rework if `cloud-sdk` adds convenience helpers later.

### 2. Ownership-verified `DisassociateFloatingIPsForServer` shared by `ServerResource.Delete` and `Update`
- **Choice**: Extend `DisassociateFloatingIPsForServer` to accept `targetServerID string` and an interface providing both `Get(context.Context, string) (*floatingipmodels.FloatingIP, error)` and `Disassociate(context.Context, string) error` (already satisfied by `*floatingips.Client`). For each `fipID`:
  1. Call `Get(ctx, fipID)`.
  2. If `IsNotFound(err)` -> `tflog.Warn` and `continue` (FIP already deleted).
  3. If `err != nil` -> `diags.AddError(...)` and `continue` (preserve `401`/`403`/`5xx`/network errors).
  4. If `fip == nil || fip.DeviceType != "server" || fip.DeviceID != targetServerID` -> `tflog.Warn` and `continue` **without calling `Disassociate`** (handles detached FIPs where `DeviceID == ""` and FIPs reassigned to another VM or non-server device).
  5. Otherwise call `Disassociate(ctx, fipID)`: if `IsNotFound(err)` -> `tflog.Warn` and `continue`; if any other `err != nil` -> `diags.AddError(...)`.
- **Callers**: Update both `ServerResource.Delete` and `ServerResource.Update` to pass `state.ID.ValueString()`.
- **Concurrency boundary**: Because VPS does not expose a conditional compare-and-disassociate endpoint, `Get` + `Disassociate` is best-effort pre-check protection rather than atomic mutual exclusion (see Risks / Trade-offs).

### 3. `ServerResource.Read` status handling and non-destructive `NICs().List` handling (including async `Create`)
- **Choice**: Refactor `MapServerToState` into a pure mapping function `MapServerWithNICsToState(ctx, serverRes, nics)` plus a deterministic fallback builder `BuildPlannedNetworkAttachments(ctx, planAttachments)` for async creation:
  - In `ServerResource.Read`:
    1. Call `vpsClient.Servers().Get(ctx, state.ID.ValueString())`. If `IsNotFound(err)` -> `resp.State.RemoveResource(ctx)`, `tflog.Warn`, return. If other error -> `AddError`, return.
    2. Inspect `serverRes.Server.Status` (case-insensitive):
       - `"DELETED"` (`servermodels.ServerStatusDeleted`) -> `resp.State.RemoveResource(ctx)`, `tflog.Warn`, return.
       - `"DELETING"` -> update `state.Status = types.StringValue(string(serverRes.Server.Status))`, keep existing `state` (preserving `network_attachment` and `floating_ip_id`), `resp.State.Set(ctx, &state)`, return without error.
    3. Call `serverRes.NICs().List(ctx)`.
       - If `IsNotFound(err)` -> `resp.State.RemoveResource(ctx)`, `tflog.Warn`, return (handles race where server disappeared between `Get` and `NICs().List`).
       - If any other `err != nil` -> `resp.Diagnostics.AddError("Read Error", ...)` and return without calling `resp.State.Set` (preserves prior Terraform state instead of wiping `network_attachment`).
       - If `len(nics) == 0` AND `strings.EqualFold(string(serverRes.Server.Status), string(servermodels.ServerStatusBuild))`: preserve existing `state.NetworkAttachment` (rather than wiping it to `[]` while VPS is still provisioning NICs) and update server scalar attributes (`Status`, etc.).
    4. Pass fetched `nics` into `MapServerWithNICsToState`.
  - In `ServerResource` validation (`ValidateConfig` / `ModifyPlan`) and `Create`:
    - Reject `wait_for_active = false` combined with any non-null `network_attachment[*].floating_ip_id` before any `POST /servers` call (because inline FIP association requires an `ACTIVE` server and `floating_ip_id` is `Optional` non-`Computed`, so returning `null` for a planned `floating_ip_id` would trigger a Terraform "inconsistent result after apply" error).
    - In `Create`, fetch `nics, err := serverRes.NICs().List(ctx)` once (eliminating the current duplicate call at lines 366 and 379).
    - If `err == nil && len(nics) > 0`: map with `MapServerWithNICsToState` and apply existing plan-order preservation.
    - If `err == nil && len(nics) == 0` (valid `wait_for_active = false` without `floating_ip_id`, server still `BUILD`): populate `state` with `serverRes.Server` fields (including `ID`) and planned `network_attachment` entries (matching plan's `network_id`, `primary`, `security_group_ids`, `floating_ip_id = null`, `ip_address` from plan or null, and `floating_ip = null`), avoiding any plan/state mismatch.
    - If `err != nil` after `Servers().Create` already succeeded (e.g., `401`/`503` on `NICs().List`): populate partial `state` with `serverRes.Server.ID` + planned `network_attachment` and call `resp.State.Set(ctx, &state)` **first** so the created server is never orphaned in VPS, then append an Error Diagnostic reporting the NIC retrieval failure.
  - In `ServerResource.Update` and `ImportState`: fetch `nics` once and fail with Error Diagnostic if `NICs().List` fails.

### 4. `WaitForServerDeleted` strict `404`-only completion with configurable poll interval
- **Choice**: Update `helper.WaitForServerDeleted` to:
  - Return `nil` **strictly and exclusively** when `IsNotFound(err)` is `true` (confirmed HTTP `404`). An HTTP `200` response—even if `server.Status == "DELETED"`—does **not** return `nil` early and keeps polling until HTTP `404` or timeout, aligning strictly with `006-server-resource` spec and APS P6.
  - Fail immediately with the underlying error when `err != nil && !IsNotFound(err) && !IsTransientError(err)` (covers `401`, `403`, `400`, `409`, `canceled`, and marshal/request errors).
  - Log `tflog.Warn` and continue polling until `deadline` / `ctx.Done()` when `IsTransientError(err)` is `true` (`429`, `5xx`, `"network"`/`"timeout"` SDK errors while parent `ctx.Err() == nil`).
  - Support an injectable poll interval (default `5 * time.Second`, overridable in tests) so `P6` unit and Terraform tests execute quickly and deterministically.

### 5. `SecurityGroupResource`, `FloatingIPResource`, and `KeypairResource` error handling
- **`SecurityGroupResource`**: Replace `strings.Contains(err.Error(), "404") || strings.Contains(err.Error(), "not found")` in `Read` and `Delete` with `helper.IsNotFound(err)`. In `Delete`, check `helper.IsConflict(err)` (HTTP `409`) first for the `Security Group In Use` diagnostic while keeping the existing regex extraction of the SG ID from the error message.
- **`FloatingIPResource`**: Add `helper.IsNotFound(err)` checks in `Read` (`RemoveResource`) and `Delete` (idempotent return). Keep `Delete` calling `vpsClient.FloatingIPs().Delete` directly—never call `Disassociate`—so VPS `400`/`409` responses when attached to an external VM propagate directly to Terraform.
- **`KeypairResource`**: Add `helper.IsNotFound(err)` checks in `Read` (`RemoveResource`) and `Delete` (idempotent return).

### 6. Schema documentation and examples alignment without wire changes
- Update `MarkdownDescription` in `internal/vps/resource/server_resource.go` for `keypair` (keypair ID), `password` (raw string Base64-encoded by provider), and `user_data` (raw cloud-init string Base64-encoded by provider).
- Update `examples/resources/zillaforge_server/resource.tf` (line 109 `keypair = zillaforge_keypair.admin.id`, line 111 raw `user_data = <<-EOF` without `base64encode(...)`) so `make generate` produces accurate examples in `docs/resources/server.md` matching `provider-contract.md`.

### 7. Real Terraform execution loopback tests + CI integration covering P1–P6
- **Helper unit tests** (`internal/vps/helper/errors_test.go`, `internal/vps/helper/server_test.go`):
  - Verify `IsNotFound`/`IsConflict`/`IsAuthError`/`IsTransientError` against all wrapped `*cloudsdk.SDKError` variants (`404` with/without `15000001`, `400`/`500` containing `"404"`/`"not found"`, `401`, `403`, `409`, `429`, `503`, `StatusCode == 0` with `Meta["category"]` = `"network"`, `"timeout"`, `"canceled"`, and `Meta == nil` permanent request error).
  - Verify `DisassociateFloatingIPsForServer` for all P4 branches including a controlled interleaving test illustrating the non-atomic `Get` -> `Disassociate` sequence.
  - Verify `WaitForServerDeleted` for P6 (`401` fails fast, HTTP `200` with `status: "DELETED"` does NOT complete early, `503` retries until `404` or timeout, permanent `StatusCode == 0` request error fails fast).
- **Real Terraform CLI / `terraform-plugin-testing` loopback tests** (`internal/vps/resource/drift_test.go`):
  - Spin up an in-process `httptest.NewServer` mock IAM + VPS API and run actual Terraform workflows using **`resource.UnitTest`** (`IsUnitTest: true`, so tests NEVER skip when `TF_ACC` is unset!) and/or direct **`terraform` CLI** subprocesses with `TF_CLI_CONFIG_FILE` `dev_overrides` executing real `terraform apply`, `terraform apply -refresh-only`, `terraform destroy`, and `terraform import` against stateful mock endpoints—verifying real Terraform exit codes, real cross-resource `terraform.tfstate` state mutations, and exact HTTP request traces:
    - **P1**: Multi-resource state (`zillaforge_server` + `zillaforge_floating_ip`, and 2 servers) where one returns `404` and the other returns `200` -> `terraform destroy -auto-approve` removes missing resource on refresh, sends `DELETE` to surviving resource, exits `0`, and empties state.
    - **P2**: Same 1-missing/1-active state -> `terraform apply -refresh-only -auto-approve` exits `0`, removes only the `404` resource, preserves active resource intact; also verifies `DELETING` server retained and `DELETED` server removed on refresh.
    - **P3**: `Read` returns `200`, `DELETE` returns `404` for each of `server`, `floating_ip`, `keypair`, and `security_group` -> `terraform destroy` exits `0` without `Delete Error`.
    - **P4**: `zillaforge_server` state with inline `network_attachment[0].floating_ip_id` under three cases (`404`, detached `device_id: ""`, reassigned `device_id: "other-server"`). Crucially, arrange for the drift/reassignment to occur **after `Read` and before `Delete`/`Update`** (and/or test `terraform destroy -refresh=false`) so state still carries `floating_ip_id` into `Delete`/`Update` and actually exercises `DisassociateFloatingIPsForServer`: assert `GET /floatingips/{fip-id}` **was called** (`>= 1`) AND `POST /floatingips/{fip-id}/disassociate` was called **`0` times**, while the server deletes/updates cleanly and exits `0`.
    - **P5**: `Read`/`Delete` receiving `401`, `403`, `400`/`409` (including in-use `FloatingIP` and `SecurityGroup`), `503` (accounting for SDK's 1 initial + 3 retries = 4 `GET` attempts), connection close, `NICs().List` `401`/`503`, and `400`/`500` containing `"404"` -> `terraform plan -refresh-only` and `terraform destroy` exit non-zero, `terraform.tfstate` resources remain intact, and `FloatingIPResource.Delete` sends zero `Disassociate` requests.
    - **P6**: `ServerResource.Delete` (`wait_for_deleted = true`) with `DELETE` returning `202` and `GET` returning `401`, `503`, or `200` `DELETED` -> never completes early; completes only upon `404`.
    - **`ImportState` `404`**: Verify `terraform import` against a `404` ID fails with an error for all 4 managed resources (including `zillaforge_floating_ip` which uses `ImportStatePassthroughID`).
    - **Async `Create` (`wait_for_active = false`)**: Verify (a) `wait_for_active = false` + `floating_ip_id` is rejected at validate/plan time with zero `POST /servers` calls, (b) valid `wait_for_active = false` (no `floating_ip_id`) lifecycle `Create (BUILD, empty NIC) -> refresh/Read (still BUILD, empty NIC preserves planned attachments) -> ACTIVE with NICs` succeeds cleanly with zero plan/state inconsistency, and (c) post-create `401`/`503` NIC failure persists `server.ID` in state before returning error.
    - **Wire contract capture**: Verify actual Terraform `apply` against loopback server sends `keypair_id` unchanged and single-Base64 `password` & `boot_script`, matching APS `provider_request_capture.mjs`.
- **CI update (`.github/workflows/test.yml`)**: Add an explicit offline test job (with `hashicorp/setup-terraform` installed, `TF_ACC` unset) running `go test -v -race -count=1 ./internal/vps/... ./internal/modifiers/... ./internal/validators/...` and verifying that all offline helper and `IsUnitTest: true` / CLI loopback Terraform tests actually execute and pass (not skipped).

## Risks / Trade-offs

- **[Risk] Non-atomic TOCTOU race between `FloatingIPs().Get` and `FloatingIPs().Disassociate`.** -> Mitigation: VPS currently lacks a conditional disassociate API (`disassociate only if device_id == X`). The `Get`-then-`Disassociate` check eliminates all pre-existing drift/reassignment hazards (APS P4 and external-VM protection) but cannot close a simultaneous in-flight reassignment arriving between the two HTTP requests. Document this boundary explicitly and avoid claiming atomic immunity; eliminating it completely would require an upstream VPS conditional API.
- **[Risk] `FloatingIPResource.ImportState` uses `ImportStatePassthroughID`, which delegates directly to `Read`.** -> Mitigation: Covered explicitly by real Terraform `import` loopback testing to verify Terraform Core rejects importing a `404` ID when `Read` calls `RemoveResource` (or switch `ImportState` to fetch explicitly if framework behavior differs).
- **[Risk] `ServerResource.Read` on a `DELETING` server skips `NICs().List`, so a NIC change during `DELETING` is not reflected.** -> Mitigation: `DELETING` is a terminal-bound transitional state where preserving the prior `network_attachment` (including `floating_ip_id`) is strictly safer than risking a partial or `404` NIC read before `Delete` finishes.
- **[Risk] `golangci-lint` (`v1.63.4`) or `make generate` diff fails CI on release.** -> Mitigation: Run `make fmt`, `make lint`, verify `make generate` idempotency on `docs/`, and run `go test -race -count=1 ./...` before tagging `v0.0.2-alpha`.
- **[Risk] APS `provider_request_capture.mjs` hardcodes `version = "0.0.1-alpha"` (line 49).** -> Mitigation: Call out explicitly in the Migration Plan and `tasks.md` follow-up that APS Phase 2 verification must update `provider_request_capture.mjs` to `0.0.2-alpha` and assert the actually loaded provider version and executable SHA-256 hash.

## Migration Plan

1. Implement code, example/doc updates, offline unit tests, real Terraform loopback P1–P6 tests, and `.github/workflows/test.yml` CI execution in `terraform-provider-zillaforge`.
2. Verify `make fmt`, `make lint`, `make generate` idempotency, `go build -v ./...`, and `go test -race -count=1 ./...` locally.
3. Update `VERSION` to `0.0.2-alpha` and record release notes in `CHANGELOG.md`.
4. Tag `v0.0.2-alpha` and publish via GitHub Actions / GoReleaser -> Terraform Registry (producing both `linux/amd64` and `linux/arm64` archives with GPG-signed `SHA256SUMS`).
5. Hand back to `/workspaces/appplaygroundservice` to execute APS `zillaforge-provider-handoff.md` Section 5:
   - Bump `docker-compose/sample/vps_cirros/main.tf` to `0.0.2-alpha` and regenerate `.terraform.lock.hcl`.
   - Update `docker-compose/docs/aps_vps_provider/provider_request_capture.mjs` from hardcoded `0.0.1-alpha` to `0.0.2-alpha`, run it, and verify the actually loaded provider version and executable SHA-256 hash.
   - Record `(0.0.2-alpha, h1_hash, executable_sha256)` in `openspec/specs/provider-integration-handoff/provider-contract.md` and APS `verified_inline_fip_safe_providers`, then execute Phase 2 live dev-environment integration verification.
