# Proposal

## Why

`make testacc` runs against an ephemeral container environment. Today `TestAccPreCheck` only verifies `ZILLAFORGE_API_KEY` and one of `ZILLAFORGE_PROJECT_ID` / `ZILLAFORGE_PROJECT_SYS_CODE`, skipping the test when they are missing. Any other missing prerequisite (flavor, volume type, image, network, external-network wiring, region/endpoints) surfaces only as a mid-suite live failure, often after minutes of execution under `-failfast`, requiring repeated re-runs to discover the next missing item.

## What Changes

- Add a shared acceptance-test precheck engine in `internal/provider` that validates in three ordered stages — (1) local input completeness (all credential/endpoint/region fields that can be checked without network I/O are aggregated together), (2) project connectivity (`cloudsdk.NewWithIdentityURL` + `Project()`), and (3) cloud prerequisites — and reports every missing item within the active stage at once before any `resource.Test` starts. SDK `List` transport/API errors are reported as fetch failures, distinct from successful-but-insufficient results.
- Support two entry points sharing the same engine:
  - **Full-suite precheck** (activated only when `ZILLAFORGE_PRECHECK_GATE=1` is set by `make testacc` without a `-run` filter): validate the complete prerequisite set (flavors >=1, volume types >=1, VRM images where `sorted[0]` is `active`/`available`, networks `ACTIVE` for the first 2 sorted by ID, and for the FIP-dependent subset, external-network attachment via `Network.Router.ExtNetworkID` read-only check) and fail fast with an aggregated report. Missing credentials cause `t.Fatalf` under the gate, not `t.Skip`.
  - **Per-test declarative precheck**: individual `TestAcc*` calls declare only prerequisites they need (e.g., `RequireNetworks(1)` vs `RequireNetworks(2)` vs `RequireNetworksWithExternalNetwork(1)` vs `RequireNetworksWithExternalNetwork(2)`), reuse cached successful `List` results within a package process, and fail with the subset report when run via `TESTARGS='-run=...'`.
- Cover external-network wiring via read-only `Networks().List(Detail: true)` inspection of `Router` / `ExtNetworkID` (no probe create/delete, no admin token required), applied only to tests that actually bind a floating IP.
- Cover volume-type prerequisite via `VolumeTypes().List()`.
- Treat `TF_ACC_IMAGES_*` filter env vars as optional notices (skip with dynamic count of affected tests) when unset; when any is set, validate the intersection actually queried by each test (e.g., repo+tag together must share the same repository, pattern via glob match), report invalid globs, and only read the variables relevant to the targeted `TESTARGS` filter.
- Update `GNUmakefile` so `make testacc` runs `testacc-precheck` automatically when `TESTARGS` contains no argv `-run` flag (argv-based inspection handling `-run Test`, `-run=Test`, `-run=^Test$` with proper `$$` escaping in recipes; bare `-run` without value is treated as invalid and fails fast), preserving `PARALLEL` and other flags, and without breaking existing CI that runs `TF_ACC=1 go test ./internal/provider/` without credentials or `ZILLAFORGE_PRECHECK_GATE`.
- Fix `TestAccServerResource_WaitForActiveFalse` to self-provision its `zillaforge_security_group` instead of depending on an existing `data.zillaforge_security_groups[0]`, removing that implicit prerequisite. Update its doc comment accordingly.
- Remove the in-step `t.Skip` from `TestAccServerResource_ChangeNetworkID` and surface its 2-network requirement via a declarative `RequireNetworks(2)` before any `resource.Test` step.

## Capabilities

### New Capabilities
- `acceptance-test-precheck`: Shared precheck engine for acceptance tests that validates provider auth/endpoints/project connectivity and ephemeral cloud prerequisites, aggregates all missing items within each stage into a single actionable report, and supports both full-suite (gated by `ZILLAFORGE_PRECHECK_GATE`) and per-test cached declaration modes.

### Modified Capabilities
- None. Existing resource/data-source runtime specs unchanged; test-only fixture prerequisites are documented via the new capability.

## Impact

- Affected code: `internal/provider/testing.go` + new `internal/provider/test_precheck.go` / `test_precheck_gate_test.go` + exported/sorted helper sharing from `internal/vps/helper/network.go` and `internal/vrm/helper/image.go`, `GNUmakefile` (`testacc-precheck` target + conditional integration), `README.md` acceptance-test section, all `internal/vps/data/*_test.go`, `internal/vps/resource/*_test.go`, `internal/vrm/data/images_data_source_test.go`, and `internal/vps/data/test_helpers_test.go`.
- Dependencies: `github.com/Zillaforge/cloud-sdk v0.0.2` (`VPS().Flavors()`, `VolumeTypes()`, `Networks()`, `VRM().Tags()`, `NewWithIdentityURL`/`Project()`); provider `resolveEndpoints` logic reused (with independent field validation before calling `resolveEndpoints`) for region/endpoint validation.
- No provider schema, runtime API, or user-facing Terraform behavior change; test-only improvement.
