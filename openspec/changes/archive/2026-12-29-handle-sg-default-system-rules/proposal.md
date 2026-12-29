# Proposal

## Why

ZillaForge VPS now automatically inserts (on create and via periodic `SyncSG` reconciliation) and protects two mandatory IPv4 system egress rules on every security group—cloud-init metadata (`egress`, `tcp`, port `80`, `169.254.169.254/32`) and DHCP (`egress`, `udp`, port `67-68`, `0.0.0.0/0`)—and rejects any attempt to delete them with HTTP `409 Conflict`. Because the `zillaforge_security_group` resource currently treats every rule returned by VPS as user-managed, applies fail with `Provider produced inconsistent result after apply`, subsequent plans show perpetual drift, updates issue failing rule deletions, and security group tests fail.

## What Changes

- Define deterministic VPS system-rule identification in the VPS security group helper for the two mandatory IPv4 egress rules (`tcp/80 -> 169.254.169.254/32` and `udp/67-68 -> 0.0.0.0/0`), using visible VPS API rule tuples for SDK filtering and normalized matching (case-insensitive protocol, equivalent port ranges such as `80-80`, and native IPv4 CIDR masking that excludes IPv4-mapped IPv6) for Terraform configuration validation.
- Filter VPS system-managed rules out of `zillaforge_security_group` resource state during `Create`, `Read`, `Update`, and `ImportState` so user-configured `egress_rule` blocks match Terraform state cleanly without phantom drift.
- Run `BuildSecurityGroupRules` preflight validation in `zillaforge_security_group` `Update` before any remote VPS writes (description update or rule deletions), guard optional `description` `PUT` updates so unknown/null omitted `Optional+Computed` plan values never overwrite an existing non-empty description, skip VPS system-managed rules during rule deletion, ignore confirmed `404` user-rule delete errors, and fail fast on non-`404` user-rule delete failures without proceeding to rule recreation.
- **BREAKING**: Reject explicit declaration of either VPS system-managed rule in `zillaforge_security_group` `egress_rule` blocks via `ValidateConfig` (safely skipping unknown elements/attributes) and via apply-time preflight in `BuildSecurityGroupRules` before modifying VPS, returning an actionable attribute error explaining that VPS manages those rules automatically.
- Keep `data.zillaforge_security_groups` returning all rules returned by VPS detail APIs (including both mandatory VPS system-managed egress rules when present) so read-only queries accurately reflect VPS-visible firewall state, and update data source acceptance test assertions accordingly.
- Update schema `MarkdownDescription` strings and regenerate provider documentation for both `zillaforge_security_group` and `zillaforge_security_groups` to document the two mandatory VPS system egress rules (without adding a separate read-only `system_rules` resource attribute).
- Add unit tests, local Terraform CLI loopback tests simulating VPS auto-injection and HTTP `409` delete protection with independent mock tuples, and acceptance test coverage for validation rejection and data source rule reporting.

## Capabilities

### Modified Capabilities
- `004-security-group-data-resource`: Update security group resource lifecycle, validation, default traffic behavior, and data source rule reporting requirements to account for the two mandatory VPS system-managed egress rules (cloud-init metadata and DHCP).

## Impact

- **Provider implementation**: `internal/vps/helper/security_group.go`, `internal/vps/resource/security_group_resource.go`, `internal/vps/data/security_groups_data_source.go`
- **Tests**: `internal/vps/helper/security_group_test.go`, `internal/vps/resource/security_group_resource_test.go`, `internal/vps/resource/drift_test.go` (and/or dedicated loopback security group tests), `internal/vps/data/security_groups_data_source_test.go`
- **Documentation**: `docs/resources/security_group.md`, `docs/data-sources/security_groups.md` (regenerated via `make generate`)
- **APIs / Dependencies**: No changes required to `github.com/Zillaforge/cloud-sdk` or `virtualplatformservice`; works directly with existing VPS API responses.
