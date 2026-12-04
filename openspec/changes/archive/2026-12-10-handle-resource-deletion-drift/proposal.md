# Proposal

## Why

When users externally delete or detach VPS resources managed by `terraform-provider-zillaforge` (for example, deleting a server, floating IP, or keypair directly in VPS outside Terraform), `0.0.1-alpha` fails `terraform plan -refresh-only` and `terraform destroy` with fatal `Read Error` or `Delete Error` diagnostics on HTTP `404` (VPS error code `15000001`). This leaves Terraform state permanently out of sync, blocks cleanup of surviving resources in the same state, and causes upstream consumers such as App Playground Service (APS) to stall in `DeleteFailed` and keep inline module floating IP disassociation gated behind `409 Conflict`. Additionally, `0.0.1-alpha` has unsafe edge cases around inline floating IP disassociation (it disassociates without verifying the FIP still belongs to the target server), `WaitForServerDeleted` (it treats any error—including `401` and `503`—as deleted), `MapServerToState` (it downgrades `NICs().List` failures to warnings that wipe `network_attachment`), and misleading `zillaforge_server` schema descriptions and examples for `keypair`, `password`, and `user_data`.

## What Changes

- Introduce a shared, structured VPS error classification helper (`internal/vps/helper/errors.go`) built on `cloud-sdk`'s existing `*cloudsdk.SDKError` via `errors.As` (requiring no `cloud-sdk` changes or version bump) to distinguish confirmed HTTP `404` (`StatusCode == 404`), conflicts (`409`), auth failures (`401`/`403`), and transient server/network failures (`429`/`5xx` or `StatusCode == 0` with `Meta["category"]` of `"network"`/`"timeout"`, excluding `"canceled"` and non-transient client marshal/request errors) without fragile substring matching.
- Implement consistent external deletion drift handling across all four managed resources (`zillaforge_server`, `zillaforge_floating_ip`, `zillaforge_keypair`, `zillaforge_security_group`):
  - `Read` removes resources from state without error on confirmed HTTP `404` (and terminal `DELETED` server status), retains transitional `DELETING` servers in state without error, and preserves state while returning Error Diagnostics on `401`/`403`/`400`/`409`/`5xx`/network failures.
  - `Delete` treats confirmed HTTP `404` as idempotent success while preserving Error Diagnostics for `401`/`403`/`400`/`409`/`5xx`/network failures.
  - `zillaforge_floating_ip` `Delete` continues calling `FloatingIPs().Delete` directly without auto-disassociating in-use floating IPs so VPS `400`/`409` dependency rejections protect external VMs.
  - All data sources and resource `ImportState` flows remain distinct and keep reporting errors when queried targets do not exist.
- Harden server helper operations (`internal/vps/helper/server.go`):
  - Update `DisassociateFloatingIPsForServer` (called by both `ServerResource.Delete` and `ServerResource.Update`) to inspect each FIP via `Get` before disassociating: skip on `404`, skip without calling `Disassociate` when `DeviceType != "server"` or `DeviceID != targetServerID`, skip `404` returned by `Disassociate`, and propagate `401`/`403`/`5xx` errors (documenting the non-atomic `Get`-then-`Disassociate` race window bounded by upstream VPS APIs).
  - Fix `WaitForServerDeleted` to return `nil` strictly on confirmed HTTP `404` only, fail fast on non-transient errors (`401`/`403`/`400`/`409`/marshal/canceled), and retry transient `429`/`5xx`/network/timeout errors until timeout.
  - Fix server NIC mapping during `Read` so `NICs().List` `404` removes the server from state and non-`404` failures return an Error Diagnostic instead of wiping `network_attachment` with a warning, and define explicit post-create fallback state for async `Create` (`wait_for_active = false`) so an already-created server ID and planned `network_attachment` are never orphaned if NICs are empty or NIC retrieval fails.
- Align `zillaforge_server` schema descriptions (`internal/vps/resource/server_resource.go`) and usage examples (`examples/resources/zillaforge_server/resource.tf`) for `keypair` (keypair ID), `password` (raw password encoded to Base64 by the provider), and `user_data` (raw cloud-init text encoded to Base64 by the provider) with the verified runtime wire contract without changing runtime encoding or request mapping, and regenerate `docs/resources/server.md` via `make generate`.
- Add deterministic offline Go unit tests and real Terraform execution loopback (`httptest`) acceptance tests covering all APS handoff verification cases (`P1`–`P6`), `ImportState` `404`, and `wait_for_active = false`, wire offline tests into `.github/workflows/test.yml`, and prepare the `0.0.2-alpha` release (`VERSION`, `CHANGELOG.md`).

## Capabilities

### New Capabilities
- `managed-resource-drift-handling`: Cross-resource lifecycle contract for all current and future ZillaForge managed resources covering structured HTTP `404` classification, `Read` state removal vs transitional retention, `Delete` idempotency, non-`404` error and state preservation, and separation from data source and import semantics.

### Modified Capabilities
- `003-keypair-data-resource`: Require `zillaforge_keypair` `Read` to remove state on confirmed `404`, `Delete` to succeed idempotently on `404`, and non-`404` errors to fail while preserving state.
- `004-security-group-data-resource`: Require `zillaforge_security_group` `Read` and `Delete` to use structured `404`/`409` classification rather than substring matching while preserving `409` in-use diagnostics and non-`404` error handling.
- `006-server-resource`: Require `zillaforge_server` drift handling (`404`/`DELETED` removal, `DELETING` retention, `Delete` `404` idempotency, strict `404`-only `WaitForServerDeleted`, non-destructive `NICs().List` error handling in `Read` and async `Create`) and align `keypair`/`password`/`user_data` schema descriptions and examples with the verified wire contract.
- `007-floating-ip-resource`: Require `zillaforge_floating_ip` `Read` `404` removal, `Delete` `404` idempotency, strict prohibition on automatic disassociation during `Delete`, and preservation of `400`/`409`/auth/server errors.
- `008-floating-ip-association`: Require ownership-verified inline floating IP disassociation (`Get` before `Disassociate`, skipping `404`/detached/reassigned FIPs without calling `Disassociate` on other servers) during both server `Delete` and `Update`.

## Impact

- **Provider implementation**: `internal/vps/helper/errors.go` (new), `internal/vps/helper/server.go`, `internal/vps/resource/{server,floating_ip,keypair,security_group}_resource.go`.
- **Examples, generated docs & release metadata**: `examples/resources/zillaforge_server/resource.tf`, `docs/resources/server.md` (via `make generate`), `VERSION` (`0.0.2-alpha`), `CHANGELOG.md`.
- **Tests & CI**: New offline helper unit tests and real Terraform CLI / `terraform-plugin-testing` loopback `httptest` suites under `internal/vps/helper/` and `internal/vps/resource/` covering APS handoff cases `P1`–`P6`, plus updating `.github/workflows/test.yml` to run offline unit and loopback tests in CI.
- **Dependencies**: No `cloud-sdk` changes or `go.mod` updates required; uses existing `github.com/Zillaforge/cloud-sdk` (`b194801149cb`) `*cloudsdk.SDKError` (including `Meta["category"]`) and `FloatingIP` model fields.
- **Downstream consumers**: Publishing `v0.0.2-alpha` unblocks APS Phase 2 handback (`docker-compose/sample/vps_cirros/main.tf`, `docker-compose/docs/aps_vps_provider/provider_request_capture.mjs`, `provider-contract.md`, and `verified_inline_fip_safe_providers` allowlist unlock).
