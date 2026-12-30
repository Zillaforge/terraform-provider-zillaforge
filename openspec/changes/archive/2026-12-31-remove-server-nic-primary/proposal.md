# Proposal

## Why

`zillaforge_server` exposes `network_attachment.primary`, but VPS has no primary NIC: the API neither accepts nor returns such a field, and the provider silently drops the configured value. Because `Read` guesses the value from network ID order, servers whose primary network does not have the lowest ID show a permanent plan diff (seen in `TestAccServerResource_MultiNetwork`), and changing `primary` fails with "Provider produced inconsistent result after apply".

## What Changes

- **BREAKING**: Remove the `primary` attribute from `zillaforge_server` `network_attachment`. Configurations that set it are rejected at validation until the line is deleted; no server is changed or recreated.
- Remove the "at most one primary" validation and the documentation claim that `primary` controls default routing.
- State written by earlier provider versions keeps working without manual state edits.
- Document that `network_attachment` block order is the NIC order sent to VPS when the server is created, that guest default routing is decided by the guest operating system, and that reordering the blocks of an existing server is not supported.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `006-server-resource`: the schema no longer supports a primary attachment; adds requirements for attachment order on create and refresh and for state written by earlier versions.

## Impact

- Provider code: server schema, model, state mapping (create, read, update), and the primary validator.
- Tests: server unit, protocol, loopback, and acceptance tests; loopback fixtures for networks and volume attachments that set `primary`.
- Documentation: server and network examples, generated docs, changelog.
- Users: must delete `primary` from configurations and any expression that reads `network_attachment[*].primary`.
- Not included: reordering the blocks of an existing server already fails today, with or without `primary`. It also involves fixed IP planning and floating IP cleanup, so it needs its own change.
- No change to `cloud-sdk` or VPS; neither has this field.
