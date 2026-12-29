# Design

## Context

See `proposal.md` for motivation and scope, and `specs/004-security-group-data-resource/spec.md` for behavioral requirements.

In `virtualplatformservice` (`utility/cloud_init_sg_rule.go`, `controllers/op/sg.go`, `jobs/opskjob/sg.go`), VPS enforces two mandatory IPv4 egress rules on every security group:
- **Cloud-init metadata**: `direction="egress"`, `protocol="tcp"`, `port_min=80`, `port_max=80`, `remote_cidr="169.254.169.254/32"`
- **DHCP**: `direction="egress"`, `protocol="udp"`, `port_min=67`, `port_max=68`, `remote_cidr="0.0.0.0/0"`

Observed VPS API constraints:
- `createOpskSg` auto-inserts both rules if absent (matching raw input fields before `genSgRuleOpt` normalization), and `jobs/opskjob/sg.go` (`SyncSG`) periodically reconciles missing system rules.
- `genSgRuleOpt` hardcodes IPv4 (`EtherType4`) during rule creation, while `appendSGDetail` handles detail reads—excluding IPv6 and `RemoteGroupID != ""` rules, mapping empty `Protocol` to `"any"`, and projecting empty `RemoteIPPrefix` to `"0.0.0.0/0"`. `SgRuleInfo` carries no `is_system` marker field.
- `RemoveSgRule` rejects deleting either rule with HTTP `409 Conflict` using exact predicates on the underlying Neutron rule.
- (Pre-existing backend gap outside this change's scope: although the provider's schema validators accept IPv6 CIDRs and the existing lifecycle spec mentions IPv6, VPS `genSgRuleOpt` hardcodes `EtherType4` and `appendSGDetail` filters out IPv6 rules.)

In this provider:
- `internal/vps/helper/security_group.go` holds `BuildSecurityGroupRules`, `MapSDKRulesToTerraform` (used exclusively by `SecurityGroupResource`), `ReorderRulesToMatchPlan`, and `MapSDKSecurityGroupToModel` (used exclusively by `SecurityGroupsDataSource`).
- `internal/vps/resource/security_group_resource.go` implements `Create`, `Read`, `Update`, `Delete`, and `ImportState`, but does not currently implement `resource.ResourceWithValidateConfig`. In `Update`, `BuildSecurityGroupRules` currently runs at line 326—*after* description `Update` (line 289) and rule deletion (line 315)—which would destroy existing user rules before rejecting a late-resolved system rule.
- `internal/vps/resource/drift_test.go` provides a local `mockVPSAPI` + real `terraform` CLI loopback test harness that executes real Terraform plans, applies, refreshes, imports, and destroys offline.

## Goals / Non-Goals

**Goals:**
- Centralize VPS system-rule identification in `internal/vps/helper/security_group.go` with strict native-IPv4 normalization on config inputs and visible-tuple matching on SDK responses.
- Exclude both system-managed rules from `zillaforge_security_group` state across `Create`, `Read`, `Update`, and `ImportState`, while verifying Terraform Core empty/null `ListNestedBlock` compatibility via real CLI loopback tests.
- Reject explicit declaration of either system-managed rule in `ValidateConfig` (safely handling unknown lists, elements, and attributes) and via apply-time preflight in `BuildSecurityGroupRules` **before any remote VPS mutation** in both `Create` and `Update`.
- Prevent `Update` from sending `DELETE` requests for VPS system-managed rules and fail fast on unexpected non-`404` user-rule deletion errors.
- Keep `data.zillaforge_security_groups` returning all rules returned by VPS detail APIs (including both system-managed rules when present) in deterministic sorted order.
- Verify all behaviors with unit tests, realistic Terraform CLI loopback tests (using independent mock system-rule tuples), and updated acceptance tests.

**Non-Goals:**
- Modifying `virtualplatformservice` or `github.com/Zillaforge/cloud-sdk` APIs/models.
- Adding a new read-only `system_rules` or `default_rules` attribute to the `zillaforge_security_group` resource schema.
- Replacing `SecurityGroupResource.Update`'s rule-replacement strategy with a diff engine.
- Fixing pre-existing non-system-rule quirks outside this scope (e.g., raw-string literal mismatch in `ReorderRulesToMatchPlan` for user rules written as `TCP` or `8080-8080`, or empty `description` mapping as `""` in Create/Update vs `null` in Read/Import).

## Decisions

### 1. Centralized system-rule matching with native-IPv4 `netip.ParsePrefix` normalization
Define the system-rule predicates in `internal/vps/helper/security_group.go`:
- **SDK visible-tuple matcher** (`IsSystemSecurityGroupRule(rule sgmodels.SecurityGroupRule) bool` and internal rule-name helper): matches `Direction == DirectionEgress`, case-insensitive `Protocol`, exact `PortMin`/`PortMax`, and normalized native IPv4 CIDR (`tcp`, `80..80`, `169.254.169.254/32` for cloud-init metadata; `udp`, `67..68`, `0.0.0.0/0` for DHCP). Because VPS returns no `is_system` flag and projects empty `RemoteIPPrefix` to `"0.0.0.0/0"`, SDK filtering necessarily identifies rules by the visible tuple returned by VPS detail APIs.
- **Terraform config matcher** (e.g., `MatchSystemEgressRuleConfig(protocol, portRange, destinationCIDR string) (string, bool)`): normalizes `strings.ToLower(protocol)`, parses `portRange` via `parsePortRange` (so `"80"` and `"80-80"` both yield `80, 80`), and parses `destinationCIDR` with `netip.ParsePrefix(destinationCIDR)` requiring `prefix.Addr().Is4()` and comparing `prefix.Masked().String()` against `"169.254.169.254/32"` or `"0.0.0.0/0"`.

**Rationale**: `netip.ParsePrefix` + `Addr().Is4()` + `Masked()` normalizes IPv4 host bits accepted by the existing CIDR validator (such as `192.0.2.7/0` → `0.0.0.0/0`) while explicitly rejecting native IPv6 and IPv4-mapped IPv6 (`::ffff:169.254.169.254/128`), avoiding Go `net.IPNet.String()`'s IPv4-mapped folding behavior. Existing protocol and port-range syntax is preserved as-is without adding whitespace trimming or numeric protocol aliases.

**Alternatives considered**:
- `net.ParseCIDR` + `ipNet.String()` → rejected because `net.IPNet.String()` can fold IPv4-mapped IPv6 addresses into IPv4 notation.
- Raw string matching (`protocol == "tcp" && port_range == "80"`) → rejected because `"TCP"`, `"80-80"`, or `"192.0.2.7/0"` create the same VPS rule and would bypass validation.

### 2. Two-stage validation (`ValidateConfig` + preflight `BuildSecurityGroupRules`) with strict unknown handling
Implement `resource.ResourceWithValidateConfig` on `SecurityGroupResource` (following `ServerResource.ValidateConfig` in `internal/vps/resource/server_resource.go`):
- In `ValidateConfig`: decode `req.Config`, return if `config.EgressRule` is null or unknown, then iterate `config.EgressRule.Elements()` as `types.Object` by index (rather than calling `ElementsAs` directly into Go structs). Skip any null or unknown object element, and skip any element where `protocol`, `port_range`, or `destination_cidr` is null or unknown (deferring unknown expressions to apply time without triggering premature struct conversion errors on dynamic/computed blocks). When all three attributes are known, invoke the shared config matcher and add an attribute error at `path.Root("egress_rule").AtListIndex(i)`.
- In `BuildSecurityGroupRules`: keep the same matcher and attribute diagnostic text so values unknown during `ValidateConfig` (e.g., computed outputs from another resource) are rejected at apply time. Additionally, if `model.IngressRule.IsUnknown()`, `model.EgressRule.IsUnknown()`, or any required rule field (`protocol`, `port_range`, `source_cidr`/`destination_cidr`) is unknown at apply time, return an error diagnostic instead of silently treating the list as empty or calling `ValueString()` to produce `""`.
- **Preflight ordering in `Create` and `Update`**: `Create` already runs `BuildSecurityGroupRules(ctx, plan)` before calling VPS. Move `BuildSecurityGroupRules(ctx, plan)` and its error check in `Update` to immediately after decoding `plan` and `state`, **before** any `SecurityGroups().Update`, `Get`, rule `Delete`, or rule `Create` call.

**Rationale**: Guarantees zero remote side effects (no description mutation and no destruction of existing user rules) when a late-resolved value hits the apply-time guard, and prevents unknown values from accidentally triggering an empty full-replacement deletion.

**Alternatives considered**:
- Plan-aware preservation of user-declared system rules (A1) → rejected because removing the block from HCL would leave the rule active in VPS, violating declarative expectations.
- Leaving `BuildSecurityGroupRules` after `Update`'s delete loop → rejected because a late-resolved system rule would wipe existing user rules on VPS before aborting.

### 3. Resource-only filtering in `MapSDKRulesToTerraform`, zero-rule state compatibility, and `ImportState` ordering
- In `MapSDKRulesToTerraform`, skip any `sdkRule` matching `IsSystemSecurityGroupRule(sdkRule)`. All four resource state paths (`Create`, `Read`, `Update`, `ImportState`) share this mapper.
- **Zero-rule `ListNestedBlock` representation**: In `terraform-plugin-framework` v1.14.1, `types.ListValueFrom` converts a `nil` Go slice to a typed null `types.List`, whereas Terraform Core can distinguish null vs known empty list depending on config/plan/state. `Create` and `Update` MUST preserve the plan's zero-rule empty/null list representation when zero user rules exist after filtering (e.g., if `plan` has a known empty list vs null, avoid flipping representation and verify with real Terraform CLI across 0-rule Create, removing the last user `egress_rule`, 0-user-rule Import, Refresh, and `plan -detailed-exitcode`). `Read` MUST preserve state-consistent empty/null representation while still reporting genuine out-of-band user rule additions or deletions.
- **`ImportState` ordering premise**: Because `ImportState` has no `plan` to reorder against, multiple user rules in the same direction are stored in VPS API order (and subsequent `Read` preserves that order). Clean post-import plans therefore assume the user's HCL omits system rules and matches the imported user rules' representation and order.
- **Data source (`MapSDKSecurityGroupToModel`)**: Left unfiltered so `data.zillaforge_security_groups` returns all rules returned by VPS detail APIs (`Get` for `id`, `List(Detail: true)` for `name`/unfiltered). Existing deterministic sorting (`port_min`, `port_max`, `protocol`, `cidr`) orders egress rules predictably: `any/all` (`0-0`), then DHCP (`udp/67-68`), then cloud-init (`tcp/80`).

**Rationale**: Clean boundary—managed resources govern only user-managed rules without drift, while the read-only data source exposes all VPS-visible rules consistent with VPS API and `user-panel`.

**Alternatives considered**:
- Filtering system rules in the data source too (B2) → rejected because it conceals real outbound rules active on the security group.

### 4. `Update` rule deletion: skip system rules and fail fast on unexpected delete errors
In `SecurityGroupResource.Update` (after preflight `BuildSecurityGroupRules` passes and optional description `Update` runs):
- **Description update guard**: `description` is `Optional+Computed`, so when omitted in HCL during a rule-only update, Terraform can plan `plan.Description` as unknown while prior `state.Description` is non-empty; in `terraform-plugin-framework` v1.14.1, `StringValue.ValueStringPointer()` returns a pointer to `""` for unknown values. Only send `SecurityGroups().Update` when `!plan.Description.IsUnknown() && !plan.Description.IsNull() && !plan.Description.Equal(state.Description)` so omitted descriptions never send an empty-string `PUT` that wipes an existing non-empty description, while explicit `description = ""` continues to clear it.
- Fetch current rules and iterate `securityGroup.Rules`:
  - If `helper.IsSystemSecurityGroupRule(rule)` → `continue` (zero `DELETE` calls sent for system rules).
  - Call `rulesClient.Delete(ctx, rule.ID)`. If `err != nil`:
    - If `helper.IsNotFound(err)` → `continue` (rule already gone).
    - Otherwise → return an error diagnostic and stop before creating new rules (avoiding Neutron duplicate-rule `409` or stale read-back).
- Recreate planned user rules and read back final state through `MapSDKRulesToTerraform` + `ReorderRulesToMatchPlan`.
- If a remote failure interrupts `Update` partway through, note that an earlier description update or already-deleted user rules may already have taken effect on VPS; once the underlying fault is resolved, a subsequent refresh/apply converges VPS and state back to the configured rules.

**Rationale**: Eliminates doomed `409` deletes on system rules while making real delete failures visible instead of silently logging a warning and failing ambiguously during rule creation.

### 5. Realistic `mockVPSAPI` with independent system-rule tuples for Terraform CLI loopback tests
Extend `mockVPSAPI` in `internal/vps/resource/drift_test.go` (and add security group lifecycle/data-source loopback tests):
- Define **independent hardcoded constants/predicates** in test code (not calling `helper.IsSystemSecurityGroupRule`) for auto-inserting cloud-init (`tcp/80 -> 169.254.169.254/32`) and DHCP (`udp/67-68 -> 0.0.0.0/0`) on `POST /security_groups` and returning HTTP `409 Conflict` on `DELETE /security_groups/{id}/rules/{ruleID}` for those two tuples.
- Support `PUT /security_groups/{id}` (description update), `POST /security_groups/{id}/rules` (rejecting duplicate rule tuples with HTTP `409`), `DELETE /security_groups/{id}/rules/{ruleID}`, and `GET /security_groups` (returning SDK envelope `{"security_groups": [...]}` with deliberately unsorted rule order when `detail=true`).
- Inspect recorded mock requests directly in tests to assert zero system-rule `DELETE` calls on `Update` and zero remote mutations on the target SG when apply-time validation rejects a late-resolved system rule.

**Rationale**: Independent mock predicates prevent a shared bug in the provider matcher from passing tests silently, while real Terraform CLI execution validates Framework/Core protocol semantics (`ValidateConfig`, `ModifyPlan`, null/empty `ListNestedBlock`, `ImportState`, `Refresh`, `plan -detailed-exitcode`).

## Risks / Trade-offs

- **[VPS adds or alters mandatory system rules in a future release]** → Matching logic is isolated in `internal/vps/helper/security_group.go` with references to `virtualplatformservice/utility/cloud_init_sg_rule.go`. If VPS later adds an `is_system` field to API/SDK, only that predicate needs updating.
- **[VPS `appendSGDetail` projects empty `RemoteIPPrefix` to `"0.0.0.0/0"`]** → An out-of-band IPv4 `egress`/`udp`/`67-68` rule created with empty `RemoteIPPrefix` in Neutron would appear in VPS detail APIs with the same visible tuple as the mandatory DHCP rule; because VPS exposes no distinguishing field, the provider identifies system rules strictly by the visible API tuple.
- **[Breaking change for existing configs that manually declared cloud-init or DHCP rules]** → Clear attribute-level error names the rule and instructs the user to remove the redundant `egress_rule` block.
- **[Pre-existing `Update` replaces rules even on description-only changes]** → Kept out of scope for diff-engine rewrite, but loopback tests explicitly cover both description-only updates and rule-only updates with `Optional+Computed` `description`.
- **[Offline tests vs live `TF_ACC=1` acceptance tests]** → `make test` and `go test -c` validate unit, loopback CLI, and acceptance compilation offline; live VPS acceptance runs (`TF_ACC=1`) remain a separate verification step requiring live VPS credentials.

## Migration Plan

- **Users without explicit cloud-init/DHCP `egress_rule` blocks**: Upgrade the provider and run a normal refresh/plan (not `-refresh=false`); any system-rule entries previously recorded in state are dropped cleanly on refresh against VPS v0.5.x, restoring zero-diff plans without HCL changes.
- **Users who manually added cloud-init or DHCP `egress_rule` blocks as a workaround**: Remove those `egress_rule` blocks from HCL after upgrading; VPS retains both rules automatically (created on SG creation and reconciled by `SyncSG`), so there is no connectivity interruption.
- **Rollback**: Reverting to the previous provider binary requires no state schema migration (no attributes added or removed), but restores the prior behavior—including post-apply inconsistency, perpetual drift, and HTTP `409` delete errors against VPS v0.5.x.
