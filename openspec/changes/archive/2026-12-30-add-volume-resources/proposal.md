# Proposal

## Why

The provider can create VPS servers but cannot manage block storage, so users must create, attach, extend, and remove data volumes by hand outside Terraform. The VPS API and the already-pinned `cloud-sdk v0.0.2` expose the needed volume operations, so the gap can be closed without a dependency upgrade.

## What Changes

- Add the `zillaforge_volume` resource: create, read, in-place update (`name`, `description`, growing `size`), delete, and import. Shrinking `size`, changing `type`, and clearing `description` are rejected at plan time.
- Add the `zillaforge_volume_attachment` resource: attach an existing volume to an existing server, detach on destroy, and import by `server_id/volume_id`. Changing either ID replaces only the attachment, never the volume or server.
- Add the `zillaforge_volumes` data source: list volumes with optional `id`, `name`, `status`, and `type` filters, including attachment information.
- Wait for asynchronous volume operations to finish, with configurable timeouts.
- Add generated documentation, examples, and a changelog entry for all three.

Out of scope:

- `snapshot_id` and `image_id` on volume creation, volume revert, and snapshot or snapshot-schedule management.
- Attaching data volumes during server creation (available on first boot). `zillaforge_server` is unchanged.
- A volume types data source.
- Changes to `cloud-sdk`, including support for clearing a description.

## Capabilities

### New Capabilities

- `volume-resource`: Lifecycle of a managed VPS block storage volume, including extension, plan-time protection against data loss, waiting, drift, and import.
- `volume-attachment`: Lifecycle of the relationship between one volume and one server, including attach, detach, replacement, drift, and import.
- `volume-data-source`: Discovery and filtering of existing volumes and their attachments.

### Modified Capabilities

- `managed-resource-drift-handling`: Delete idempotency is clarified for relationship resources such as attachments, where HTTP `404` from one endpoint does not by itself prove that the relationship is gone.

## Impact

- **Code**: new files under `internal/vps/{model,helper,resource,data}`, new plan modifiers and validators where needed, and registration in `internal/provider/provider.go`.
- **Tests**: new unit, loopback, and acceptance tests; volume endpoints added to the mock API in `internal/vps/resource/drift_test.go`.
- **Docs**: `docs/`, `examples/`, and `CHANGELOG.md`.
- **APIs used**: `/volumes`, `/volumes/{id}`, `/volumes/{id}/action` (extend), `/servers/{id}`, and `/servers/{id}/volumes/{volume-id}`.
- **Dependencies**: none added or upgraded.
- **Compatibility**: additive only; existing configurations and state are unaffected.
