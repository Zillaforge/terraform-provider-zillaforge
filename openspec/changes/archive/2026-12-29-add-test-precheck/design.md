# Design

## Context

- `make testacc` (`GNUmakefile:32-37`) runs `TF_ACC=1 go test -coverprofile=coverage.out --count 1 -v -cover -timeout 120m -failfast ./... $(TESTARGS)` with optional `PARALLEL`. Today `internal/provider/testing.go:35` only checks `ZILLAFORGE_API_KEY` and one project selector, calling `t.Skip` on failure. All other prerequisites surface as mid-suite live failures.
- Provider endpoint resolution lives in `internal/provider/provider.go:99-122,191-213` (`resolveEndpoints`, `isValidEndpoint`, `isValidJWTFormat`, `regionalEndpoints`) and SDK construction via `cloudsdk.NewWithIdentityURL` + `client.Project(ctx, idOrCode)`. The precheck engine must reuse these rules without losing per-field error aggregation (existing `resolveEndpoints` returns early on first error).
- Cloud SDK `v0.0.2` exposes `ProjectClient.VPS().Flavors().List`, `VolumeTypes().List`, `Networks().List(&ListNetworksOptions{Detail: boolPtr(true)})` (with `Network.Router` / `ExtNetworkID` / `ExtNetwork`), and `ProjectClient.VRM().Tags().List` (with `Tag.Repository`, `Status`). `sortNetworksDeterministic` is currently unexported in `internal/vps/helper/network.go:57`; it will be exported (or a thin exported wrapper added) in that package and consumed by `internal/provider` so the engine sorts identically to fixtures. Filtered-image registry will live in a neutral `internal/acceptancetest` package so both `internal/provider` (gate) and `internal/vrm/data` (per-test) can import the single source of truth without cycles.
- CI has two jobs in `.github/workflows/test.yml`: `offline-test` (lines 56-74) and `test` (lines 76-106, `TF_ACC=1 go test ./internal/provider/` without credentials). The gate must not affect either when `ZILLAFORGE_PRECHECK_GATE` is unset.

See `proposal.md` for motivation and `specs/acceptance-test-precheck/spec.md` for normative behavior.

## Goals / Non-Goals

**Goals:**
- Single aggregated failure per stage: local inputs (all fields checked before any I/O), then connectivity, then cloud prerequisites (with SDK fetch errors distinct from zero-resource counts).
- Dual entry points sharing one engine with explicit gate activation (`ZILLAFORGE_PRECHECK_GATE=1`): full-suite (no `-run`) vs per-test declarative with package-local caching that includes empty success and excludes errors.
- Zero side effects: read-only `List` only; no admin calls.
- No CI breakage: gate not activated by generic `go test` invocations.

**Non-Goals:**
- Changing provider runtime schema or lifecycle.
- Auto-provisioning quotas/permissions.
- Replacing acceptance assertions; only precheck wiring and the `WaitForActiveFalse` SG fixture change.

## Decisions

### Decision 1: Engine location and shared helpers

- **Choice:** Implement engine in `internal/provider` (`internal/provider/test_precheck.go` + `internal/provider/test_precheck_test.go` + `internal/provider/test_precheck_gate_test.go` for the gate entry point), exposing:
  - `TestAccPreCheckWithRequirements(t, ...RequireOpt)` for per-test use.
  - `TestAccFullSuitePreCheck(t)` for the `make testacc` gate (skips when `ZILLAFORGE_PRECHECK_GATE` not set).
  - Requirement options: `RequireFlavors()`, `RequireVolumeTypes()`, `RequireImages()`, `RequireNetworks(n)`, `RequireNetworksWithExternalNetwork(n)`, plus unified image-filter option `RequireImageFilterCase(name string) RequireOpt` (single API).
- Filtered-image registry: single source of truth lives in a neutral importable package `internal/acceptancetest/image_filter_registry.go` (no `internal/provider` or `internal/vrm/data` ownership) to allow both to import without cycles and avoid dual maintenance. It exports `type ImageFilterCase struct { TestName string; EnvVars []string; Validate func(tags []*common.Tag, env map[string]string) error }` and `var FilteredImageTests []ImageFilterCase` where `Validate` returns typed sentinel errors `ErrMissingEnv` (optional var not set → `t.Skip`), `ErrInvalidGlob` (pattern parse error → `t.Fatalf`), or `ErrNoMatch` (intersection no result → `t.Fatalf`). `internal/acceptancetest` has no provider dependency. `internal/provider` exports `RequireImageFilterCase(name string) RequireOpt` which looks up the registry case by `TestName` and validates current env against cached tags — this is the only mapping, used by both per-test calls and full-suite gate via `provider.RequireImageFilterCase("RepositoryAndTag")`. Both entry points use the same `[]ImageFilterCase` registry.
- Complete filtered-image case mapping (canonical, owned by the registry) used by both per-test and full-suite paths — all via the neutral registry API:
  | Test | Required env | Registry Validate semantics |
  |------|--------------|--------------|
  | `RepositoryAndTag` | `TF_ACC_IMAGES_REPOSITORY` + `TF_ACC_IMAGES_TAG` | intersection: same `Repository.Name` with `Status` active/available → `ErrNoMatch` if not found; `ErrMissingEnv` if either var missing |
  | `AttributeReference` | `TF_ACC_IMAGES_REPOSITORY` + `TF_ACC_IMAGES_TAG` | same intersection as RepositoryAndTag (second repo+tag case) |
  | `RepositoryOnly` | `TF_ACC_IMAGES_REPOSITORY` | repo exists with >=1 active/available tag → `ErrNoMatch` if repo missing |
  | `TagOnly` | `TF_ACC_IMAGES_TAG` | tag exists across any repo, active/available → `ErrNoMatch` if not found |
  | `TagPattern_Wildcard` | `TF_ACC_IMAGES_TAG_PATTERN` | glob compiles and has >=1 active/available match; invalid glob → `ErrInvalidGlob` |
  | `TagPattern_NoMatches` | none | negative fixture, no env — always passes registry, `t.Skip` via test logic |
  | `NonExistentRepository` | none | negative fixture, no env — no registry check |
  | `MutualExclusivity` | none | schema validation, no env — no registry check |
  | `SpecialCharacters` | `TF_ACC_IMAGES_TAG_SPECIAL` | tag exists active/available → `ErrNoMatch` if not found |
  | `NoFilters` | none | base `RequireImages()` (sorted[0] active/available) — not filtered, not part of registry |
- Reuse `resolveEndpoints` only after independent field validation (see Decision 2). Export `SortNetworksDeterministic` via an exported wrapper in `internal/vps/helper` so `internal/provider` sorts identically to fixtures.
- **Alternative considered:** `internal/testutil` — rejected due to duplicated validation and extra import graph. Separate exported helper package also rejected because provider validation is the source of truth.

### Decision 2: Three-stage validation, independent field checks, and cache semantics

- **Stage 1 — Local input completeness (no I/O, fully aggregated):** Resolve `region` first following `provider.Configure` lines 191-197: read from config, fall back to `ZILLAFORGE_REGION` env, then default to `"legacy"` when still empty. Validate each explicit field independently (collecting all failures): `ZILLAFORGE_API_KEY` JWT triple-segment, `ZILLAFORGE_PROJECT_ID` vs `ZILLAFORGE_PROJECT_SYS_CODE` exclusivity, `ZILLAFORGE_REGION` (after defaulting) against `regionalEndpoints` keys, `ZILLAFORGE_API_ENDPOINT` via `isValidEndpoint` when non-empty, `ZILLAFORGE_IDENTITY_ENDPOINT` via `isValidEndpoint` when non-empty. Only if stage 1 has zero failures, call `resolveEndpoints(effectiveRegion, effectiveAPI, effectiveIdentity)` to compute effective endpoints for stage 2 (explicit endpoint values override regional defaults, matching provider precedence). This ensures three simultaneously invalid inputs (e.g., bad region + both endpoint URLs) are all reported and no SDK request is issued, while an environment with only valid credentials/project and no explicit region/endpoints correctly defaults to `legacy` and is not blocked. Additional cases: unset region + unset endpoints → defaults to `legacy` and passes; explicit `api_endpoint` overrides regional default.
- **Stage 2 — Project connectivity:** Construct SDK client via `newClientWrapper(effectiveAPI, effectiveIdentity, apiKey)` and call `Project(ctx, idOrCode)`. Report connectivity failure with resolved endpoints and fix guidance. Only proceed if stage 2 passes.
- **Stage 3 — Cloud prerequisites:** Issue SDK `List` calls (flavors, volume types, tags, networks Detail true). For each prerequisite type, distinguish: (a) fetch error → report as `fetch failed: <err>` with remediation; (b) success (including empty list) → evaluate against thresholds and report observed vs required if insufficient. Aggregate every unsatisfied/insufficient prerequisite before `t.Fatalf`.
- **Cache and concurrency:** Successful `List` results (including empty lists) are cached per `(projectID+effectiveAPI+effectiveIdentity+prerequisiteType)` within a test package process. Fetch errors are not cached, allowing retry on next declaration. Different thresholds reuse the same cached list. Concurrency is handled via a `sync.Mutex`-protected `map[string]*inflight` where `inflight` holds `done chan struct{}` plus `result`/`err`. The first caller creates the entry and issues the SDK call; concurrent callers wait on `done` and share the same result (success or error). On error, the inflight entry is deleted without populating the success cache, so the next declaration retries. `sync.Once` is not used per key because `Once.Do` would permanently cache the error state. The full-suite gate runs as a separate `go test` process (`testacc-precheck` target), so its process does not warm per-package caches — each `go test ./...` package still builds its own cache on first use.
- **Reporting:** On failure, `t.Fatalf` with banner including stage, endpoints, project, region, and per-prerequisite lines. SDK errors rendered with original error, not zero counts.

### Decision 3: Concrete prerequisite thresholds and fixture-accurate ordering

- **Flavors:** `Flavors().List()` length >=1.
- **Volume types:** `VolumeTypes().List()` (`[]string`) length >=1.
- **Images (VRM tags):** `VRM().Tags().List(nil)` → sort via `SortTagsDeterministic` (`repository_name` asc, `tag_name` asc) → require `len(sorted) >=1` and `sorted[0].Status` is `active`/`available`. Filtering to active before sorting would incorrectly pass when `sorted[0]` is `queued` but `sorted[1]` is `active`.
- **Networks:** `VPS().Networks().List(&ListNetworksOptions{Detail: boolPtr(true)})` → sort by ID via exported `SortNetworksDeterministic` → for `RequireNetworks(N)`, require `len >= N` and each of `sorted[0..N-1]` has `Status == "ACTIVE"` (not "at least N ACTIVE anywhere"). `RequireNetworksWithExternalNetwork(N)` additionally requires each of those N has `Router != nil && RouterID != "" && (Router.ExtNetworkID != "" || Router.ExtNetwork != nil)`.
- **Per-fixture mapping (used by tasks 3.x/5.x):**
  | Fixture | Prereqs |
  |---------|---------|
  | `TestAccServerResource_basic` / `WaitForActiveFalse` / `WithOptions` / `SingleNICMultipleSG` / `Destroy` / `Update*` / `Modify*PlanReject` / `IgnoreRuntimeOnly` / `UpdateSecurityGroupIDs` / `Import*` | `Flavors+VolumeTypes+Images+Networks(1)` |
  | `TestAccServerResource_MultiNetwork` / `ChangeNetworkID` | `Flavors+VolumeTypes+Images+Networks(2)` (no external required) |
  | `TestAccServerResource_FloatingIP_AssociateCreate` / `FloatingIP_AssociateExisting` / `FloatingIP_Disassociate` / `_DisassociateIdempotent` / `_Swap` / `_SwapNoRecreate` / `FloatingIP_Import` (single-NIC) | `Flavors+VolumeTypes+Images+NetworksWithExternal(1)` |
  | `TestAccServerResource_FloatingIP_Multiple` | `Flavors+VolumeTypes+Images+NetworksWithExternal(2)` |
  | Standalone `zillaforge_floating_ip` resource tests (`TestAccFloatingIPResource_*`) | no network prerequisite beyond auth (FIP allocation endpoint only) |
  | `TestAccSecurityGroup_DeleteBlockedWhenAttached` | `Flavors+VolumeTypes+Images+Networks(1)` |
- **TF_ACC_IMAGES_*:** Per Decision 1 neutral registry mapping; when `-run` is set, only variables relevant to matching test names are validated via `RequireImageFilterCase`. Unset vars emit `[i]` with count computed by scanning the neutral registry in `internal/acceptancetest`. Full-suite gate reuses the same registry to compute skip counts and intersection checks.

### Decision 4: Full-suite vs per-test mode selection and argv-based TESTARGS handling

- **GNUmakefile:** Add `testacc-precheck` target:
  ```make
  testacc-precheck:
  	ZILLAFORGE_PRECHECK_GATE=1 TF_ACC=1 go test -run='^TestAccFullSuitePreCheck$$' -count=1 -v ./internal/provider/
  ```
  Modify `testacc` to inspect the argv that will be passed to `go test` via a helper script (not inline shell case) to avoid the `$$` vs `$` double-expansion and unterminated-quote issues reproduced in review:
  ```make
  testacc:
  	@echo "Running acceptance tests with -parallel=$(PARALLEL)"; \
  	if scripts/test_has_run.sh $(TESTARGS); then \
  	  TF_ACC=1 go test -coverprofile=coverage.out --count 1 -v -cover -timeout 120m -failfast -parallel $(PARALLEL) ./... $(TESTARGS); \
  	else \
  	  rc=$$?; if [ $$rc -eq 2 ]; then echo "error: -run flag requires an argument" >&2; exit 2; fi; \
  	  $(MAKE) testacc-precheck && TF_ACC=1 go test -coverprofile=coverage.out --count 1 -v -cover -timeout 120m -failfast -parallel $(PARALLEL) ./... $(TESTARGS); \
  	fi
  ```
  Helper `scripts/test_has_run.sh` (new, tested) implements argv-accurate detection: it receives the exact `$(TESTARGS)` word-split tokens as its own `"$@"` — no `eval set --` re-parse, because `"$@"` already preserves the shell's quoting and word boundaries for literal values and embedded spaces/trailing `$`. It iterates argv handling supported forms `-run <arg>`, `-run=<arg>`, `--run <arg>`, `--run=<arg>` (all four); bare `-run`/`--run` without following value or with empty `=` value exits 2; it distinguishes boolean flags (`-v`, `-cover`, which take no value) from valued flags (`-count`, `-coverprofile`, `-run`, `-parallel`, `-timeout`, `-arg`, etc.) and flag=value forms — only valued flags consume the next token, so `TESTARGS='-v -run TestAccKeypair'` correctly bypasses (boolean `-v` does not consume `-run`), `TESTARGS='-coverprofile -run Test'` does not bypass (valued flag consumes `-run` as its filename value), and `TESTARGS='--args -run Test'` does not bypass because scanning stops at `-args`/`--args`/`--` (tokens after are for the test binary, not `go test`). Only literal flag names are matched, not a flag value that merely equals `-run` (e.g., `TESTARGS='-other foo'` where `foo` is `-run` as independent token is handled by valued-flag skipping). Unsupported combined short flags (e.g., `-run` inside `-vrun`) are treated as not present (exit 1, run gate). This handles `-run Test`, `-run=Test`, `--run Test`, `-run='^Test with space$$'` (caller writes `$$` so Make preserves one `$`; helper's `"$@"` preserves quoted space/`$`), trailing `$`, and `-args`/`--args` isolation. Exit 0 means filter present (skip gate), exit 1 means no filter (run gate), exit 2 means bare/invalid `-run`. Supported forms and escaping (caller must write `TESTARGS='-run=^Test$$'` with doubled `$$` for Make; recipe uses `$$` only for own variables like `$$rc`) are documented in task 2.1. Minimal inline `case "-run|-run=*"` that broke on bare `-run`, double-expansion, and untracked flag values is explicitly rejected.
- **Per-test API:** `TestAccPreCheck(t)` retained as alias to `TestAccPreCheckWithRequirements(t)` for auth-only tests. `TestAccFullSuitePreCheck` checks `ZILLAFORGE_PRECHECK_GATE` first (`t.Skip` when not set), then validates the full set (`RequireFlavors+RequireVolumeTypes+RequireImages+RequireNetworks(2)+RequireNetworksWithExternalNetwork(2)` plus optional image-filter registry) and on failure uses `t.Fatalf` even when credentials absent.

### Decision 5: CI compatibility

- CI `offline-test` job does not set `TF_ACC`, so gate not involved.
- CI `test` job (`test.yml:76-106`) runs `TF_ACC=1 go test -v -cover ./internal/provider/` directly, without `ZILLAFORGE_PRECHECK_GATE` and without `TESTARGS`. Gate test sees missing env var and does `t.Skip`, preserving existing behavior. Task 2.2 verifies the literal CI command.

### Decision 6: Remove WaitForActiveFalse's external SG dependency and ChangeNetworkID skip

- Update `internal/vps/resource/server_resource_test.go:TestAccServerResource_WaitForActiveFalse` from `data "zillaforge_security_groups"` to `resource "zillaforge_security_group" "sg" { name = "%s-sg" }`, matching existing patterns. Update doc comment prerequisites to list `flavors[0], images[0], networks[0]` only.
- Update `TestAccServerResource_ChangeNetworkID` to declare `RequireNetworks(2)` via `TestAccPreCheckWithRequirements` before any step and delete the in-step `t.Skip("only one network available; ...")` (lines 335).

## Risks / Trade-offs

- **[Stale cache after mid-suite creation]** → Cache is per `go test` invocation; full-suite gate process does not warm per-package caches. Mitigation: caches capture baseline before any mutation; tests must not rely on precheck to detect mid-suite creations.
- **[External-network check is indirect]** → Via `Network.Router.ExtNetworkID` only, not FIP pool capacity. Mitigation: accepted; probe would be side-effectful.
- **[Network sort stability]** → Mitigation: reuse exported `SortNetworksDeterministic` via shared helper.
- **[Argv inspection correctness]** → Validated via stub that asserts final argv and exit codes for patterns with trailing `$`, spaces, and `-args` isolation; helper script is unit-tested directly.
- **[Gate flag propagation]** → If a developer manually runs `TF_ACC=1 go test -run=TestAccFullSuitePreCheck` without the env var, gate skips rather than validates. Mitigation: document the gate is only meaningful via `make testacc-precheck` or with `ZILLAFORGE_PRECHECK_GATE=1` explicitly.

## Migration Plan

1. Land engine (`internal/provider/test_precheck.go` + `test_precheck_test.go` + `test_precheck_gate_test.go`), helper export (`internal/vps/helper/network.go` + `internal/acceptancetest/image_filter_registry.go` + `scripts/test_has_run.sh`), and `GNUmakefile` gate; update `WaitForActiveFalse` fixture and `ChangeNetworkID` skip removal.
2. Migrate `*_test.go` files incrementally per package, verifying `go vet` + `go test -v -race -count=1 ./internal/provider/... ./internal/vps/... ./internal/validators/...` offline with `TF_ACC` unset.
3. Update `README.md` acceptance-test section and run `openspec validate --strict` after sync/archive.

## Open Questions

- None.
