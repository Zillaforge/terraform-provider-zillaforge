# Design

## Context

See proposal.md for motivation. Current state that shapes the approach:

- `BuildServerCreateRequest` (`internal/vps/helper/server.go`) builds the NIC list in block order and never sends `primary`. VPS creates ports in that order and passes them to Nova in the same order.
- `primary` is derived in four places: `MapServerWithNICsToState` and `BuildPlannedNetworkAttachments` in the helper, and `resolveAttachmentPrimary` / `Read` in `server_resource.go`.
- The resource schema has no explicit version (0) and no state upgrader.

The two failures in the proposal (high-ID primary and `primary` toggle) were reproduced against the loopback mock on the current code.

## Goals / Non-Goals

**Goals:**
- No provider-invented NIC attribute left in schema, state, or documentation.
- No state migration work for users beyond deleting the `primary` line.

**Non-Goals:**
- Controlling guest default routing or reordering NICs on an existing server.
- Supporting block reordering on an existing server. It fails today for three separate reasons: `Update` saves the prior order when no VPS change is needed; the `ip_address` plan modifier compares by list index and overwrites configured fixed IPs with unknown; and a retained floating IP cleanup candidate can turn a reorder into a floating IP disassociation. None of them depends on `primary`.
- Changing `network_attachment` from a list to a set.
- `cloud-sdk` changes.

## Decisions

### Remove `primary` directly instead of deprecating it

The value never had an effect on VPS, and keeping it means maintaining a value that can only be echoed back. The provider is still at an alpha release, so the break is acceptable now. Alternatives: deprecate first (keeps misleading behavior for another release); make `primary` move its NIC to the front on create (works only on create and still does not guarantee routing).

### No schema version bump or state upgrader

For an unchanged schema version, terraform-plugin-framework (v1.14.1) decodes stored state while ignoring attributes missing from the schema, at every nesting level. Bumping the version would require an upgrader that does the same thing, and would prevent older provider versions from reading the state on rollback. A test with stored state containing `primary` guards this dependency on framework behavior.

### Keep `Read` ordering as is

`Read` already follows prior state order and appends unknown NICs sorted by network ID. Only the `primary` handling is removed. After import there is no prior order, so attachments are sorted by network ID, as today; documentation tells users to write the blocks in that order.

## Risks / Trade-offs

- [Configurations and modules using `primary` stop validating] → List it as a breaking change in the changelog with the exact fix.
- [Users expect the first block to control routing] → Documentation states what block order does and does not do.
- [Users replace `primary = true` by moving that block to the front and hit the existing reorder failure] → Changelog and schema documentation say to delete the line only and keep the block order.
- [Large mechanical test edit hides lost coverage] → Only `primary` fixtures and assertions are removed; tests that exist solely for `primary` are deleted, all others keep their remaining assertions.

## Migration Plan

1. Upgrade the provider and delete `primary` from every `network_attachment` block and any expression reading it. Keep the existing block order.
2. Run `terraform plan`; no change is expected from the removal.

Rollback: install the previous version. It reads the newer state with `primary` unset and fills it on refresh, so its original behavior, including the false diff, returns.
