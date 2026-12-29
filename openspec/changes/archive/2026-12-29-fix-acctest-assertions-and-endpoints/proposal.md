# Proposal

## Why

Running the live acceptance test suite (`make testacc`) against an ephemeral ZillaForge environment with split or custom endpoints exposed three test-only defects that produce false failures even though the provider behaves as specified:

1. `TestAccFlavorDataSource_apiErrorHandling` and `TestAccNetworkDataSource_apiErrorHandling` override `api_endpoint` to `http://127.0.0.1:1` while also supplying a dummy `api_key` and inheriting `ZILLAFORGE_IDENTITY_ENDPOINT` (or regional IAM default) from the environment. As a result, provider initialization fails with HTTP 403 from the live IAM server instead of exercising data-source API network error handling (and relying on hardcoded port 1 adds an unnecessary environmental assumption).
2. `TestAccKeypairResource_InvalidPublicKey` asserts an outdated, overly narrow regex (`failed to generate fingerprint`), failing against current VPS API validation errors (`HTTP 400 (code 11020001): Invalid Input[invalid public key: parse ssh public key failed: ssh: no key found]`).
3. `TestAccServerResource_WaitForActiveFalse` still sets `ExpectNonEmptyPlan: true`, a legacy assertion from before asynchronous server creation preserved `network_attachment` state during `BUILD` refreshes. Now that post-apply refresh produces an empty plan when no real drift occurs, the test fails even when server creation succeeds.

Fixing these three test defects first removes noisy false failures before tackling separate provider or environment issues (such as `zillaforge_security_group` default egress rules or multi-network ephemeral prerequisites).

## What Changes

- Fix `TestAccFlavorDataSource_apiErrorHandling` in `internal/vps/data/flavor_data_source_test.go` and `TestAccNetworkDataSource_apiErrorHandling` in `internal/vps/data/network_data_source_test.go` so they initialize the provider with the configured acceptance IAM credentials/identity endpoint, point only `api_endpoint` at a test-owned loopback TCP listener that accepts and immediately closes connections, and assert a paragraph-bounded regex anchored to each data source's provider error detail and SDK transport error marker.
- Update `TestAccKeypairResource_InvalidPublicKey` in `internal/vps/resource/keypair_resource_test.go` to use a paragraph-bounded regex anchored to `Unable to create keypair:` that matches both current VPS invalid-public-key validation messages (`invalid public key`, `parse ssh public key`) and the legacy error string (`failed to generate fingerprint`), without accepting unrelated or cross-diagnostic errors.
- Remove `ExpectNonEmptyPlan: true` from `TestAccServerResource_WaitForActiveFalse` in `internal/vps/resource/server_resource_test.go` so the Terraform test harness enforces a no-op post-apply refresh plan (surfacing any real drift instead of masking it).
- Add targeted unit tests for the new error-matching regex patterns (covering legacy/current wrapped CLI outputs including tokens starting continuation lines, plus negative unrelated, intra-phrase blank-line, and cross-diagnostic cases).
- **Out of scope** (explicitly deferred to separate changes):
  - `zillaforge_security_group` provider handling of backend auto-injected default egress rules (item #1).
  - Switching `TestAccServerResource_WaitForActiveFalse` from `data "zillaforge_security_groups"` to `resource "zillaforge_security_group"` (intentionally deferred so this test passes immediately without being blocked by item #1).
  - Ephemeral multi-network environment provisioning / preflight tooling (item #4).

## Capabilities

### New Capabilities
- None.

### Modified Capabilities
- None. All three fixes align existing acceptance tests with already-specified provider behavior in `002-flavor-network-datasources`, `003-keypair-data-resource`, and `006-server-resource` without altering any provider runtime requirements (`skip_specs: true` is set in `.openspec.yaml`).

## Impact

- Affected files (test-only, no production provider code changes):
  - `internal/vps/data/flavor_data_source_test.go`
  - `internal/vps/data/network_data_source_test.go`
  - `internal/vps/resource/keypair_resource_test.go`
  - `internal/vps/resource/server_resource_test.go`
- No public schema, API, dependency, or breaking changes.
