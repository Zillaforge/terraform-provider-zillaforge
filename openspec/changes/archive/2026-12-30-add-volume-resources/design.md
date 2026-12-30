# Design

## Context

See `proposal.md` for motivation. Existing conventions are models in `internal/vps/model`, mapping and waiters in `internal/vps/helper`, and resources and data sources in `internal/vps/{resource,data}`. Offline end-to-end tests run the real Terraform CLI against `mockVPSAPI` in `internal/vps/resource/drift_test.go`.

The following behavior was confirmed by reading the VPS backend source (`virtualplatformservice` 0.5.7) and `cloud-sdk v0.0.2`. It has not yet been exercised against a live environment.

| Observed behavior | Source |
|---|---|
| Create returns the volume immediately with the Cinder status. An unknown type can return `404`. | `controllers/op/volume.go` `CreateVolume` |
| Extend synchronizes only `status`; `size` is updated later by a background job (default every 10 s). | `ExtendVolume`, `jobs/opskjob/volume.go` |
| Statuses mix case: Cinder values are lower case; VPS writes `ERROR`, `DELETING`, and `DELETED`. | `jobs/opskjob/utils.go`, `controllers/op/common.go` |
| Delete marks the record `DELETING`; `GET` returns `404` after the background job confirms removal. | `DeleteVolume`, `onOpskMissing` |
| Delete returns `409` when VPS snapshots exist. Otherwise it removes snapshot schedules before asking Cinder to delete, so a later rejection (for example, volume in use) has already lost them. | `DeleteVolume` |
| When a VRM snapshot exists, delete skips Cinder and soft-deletes the VPS record immediately, even for an attached volume; a GC job removes the physical volume later. | `DeleteVolume` |
| Create converts `size` from `int` to `int32` without a range check. | `controllers/api/user/ctl_volume.go` |
| Only `CreateVolume` writes volume records. A server's system disk is created by Nova and has no record, so looking it up as a volume returns `404`. | `controllers/op/{volume,server}.go` |
| `GET /volumes/{id}` reads attachments live from Cinder, while `status` comes from the VPS database and can lag. An attachment whose server is unknown has empty fields. | `appendVolumeDetail` |
| `GET /servers/{id}/volumes` returns an empty list with HTTP 200 when the server is unavailable. | `ListServerDisks` |
| Volume action `detach` ignores `server_id` and detaches whichever server holds the volume. | `controllers/api/user/ctl_volume.go`, `DetachVolume` |
| `DELETE /servers/{id}/volumes/{volume-id}` verifies that the volume is on that server. | `RemoveServerDisk` |
| Attach requires status `available` in the VPS database. | `AddServerDisk` |
| The SDK omits an empty `description` on update, so it cannot be cleared. | `UpdateVolumeRequest` |
| The SDK volume waiter matches only lower-case `error` and stops on any polling error. | `waiters_volumes.go` |

## Goals / Non-Goals

**Goals:**

- Never destroy or move data as an implicit side effect of a configuration change.
- Make completion of each operation mean that the next dependent operation can start.
- Keep `zillaforge_server` code untouched.

**Non-Goals:**

- Correcting backend or SDK behavior.
- Coordinating volumes attached by means other than `zillaforge_volume_attachment`.
- Refactoring existing server waiters or timeout handling.

## Decisions

### 1. A separate attachment resource

Attachment is its own resource. References give Terraform the correct order: create volume and server, then attach; detach, then delete. An inline block on the server would not guarantee detachment before a removed volume is deleted, and would add another failure path to an already large resource. A `server_id` on the volume would mix volume creation failures with attachment failures.

The cost is that a data volume is not present on first boot. An inline option can be added later without breaking this design.

### 2. Reject `type` changes and shrinking rather than replace

This matches how `flavor_id` and `image_id` behave. `type` uses a new modifier rather than `ImmutableAttributePlanModifier`, whose fixed message can mention neither the taint procedure nor data loss. Another int64 modifier rejects a smaller `size`, and a string modifier rejects clearing `description`. All three do nothing when prior state is null or the planned value is unknown.

`RequiresReplace` was rejected because an edit could silently schedule data loss.

`terraform apply -replace` does not bypass this: Terraform first plans against the prior state, where the modifier returns an error. A tainted resource is planned with null prior state, so the documented procedure is `terraform taint` followed by apply. Diagnostics and docs must describe taint, not `-replace`, and state that data is lost. The volume must be detached and have no snapshots; when the attachment references `zillaforge_volume.x.id`, Terraform replaces the attachment as well and detaches first. A loopback test proves this procedure.

`Update` repeats all three checks, using the same comparison and diagnostic functions, before its first mutation. This covers values that were unknown during planning. `size` is limited to the int32 range by a schema validator, because the backend would otherwise wrap an oversized create. Create and update also recheck the range and that `name`, `type`, and a non-null `description` are not empty, since schema validators skip unknown values. An empty `description` is invalid, whereas a null one means unset.

### 3. Update order and partial state

`Update` sends metadata first (only when changed), writes the result to response state, then extends if needed. If extension fails, state therefore holds the new metadata and last observed size. If extension was accepted but timed out, the next refresh picks up the real size. If the volume settles above the requested size, the update fails and records the observed size, because Terraform does not accept a result that differs from a known plan.

A timeout-only change performs no mutation, but still reads the volume to fill computed values.

`status` has no `UseStateForUnknown`, because it can change during any update. `id` and `created_at` do.

### 4. Provider-owned volume waiters

A small polling helper in `internal/vps/helper/volume.go` is shared by all operations. It takes a volume getter, timeout, and condition; polls immediately and then at an interval that tests can override; validates the returned ID; retries errors for which `IsTransientError` is true; and stops on other errors, cancellation, or timeout. HTTP `404` is passed to the condition. Errors include the last observed status.

| Operation | Complete when | Fail immediately when |
|---|---|---|
| Create | status is `available` | error status, `404` |
| Extend | size equals the target, and status is `available` or `in-use` | error status, `404`, or a settled size above the target |
| Delete | `404` | non-transient error |
| Attach | recorded server is in attachments, and status is `in-use` | error status, `404` |
| Detach | the pair is classified as detached (below) | error status while recorded server is still attached |

An error status is `error` or starts with `error_`, ignoring case. Delete deliberately ignores error status because deleting a failed volume passes through it; `DELETED` with HTTP 200 continues polling, matching server behavior.

One pure function classifies the recorded pair for Read, Delete, and the never-observed case. The first match wins:

| Order | Volume lookup | Result |
|---|---|---|
| 1 | HTTP `404` | detached |
| 2 | Recorded server is listed | attached |
| 3 | Any attachment has an empty server ID | undetermined |
| 4 | One or more other servers are listed | detached |
| 5 | Nothing listed; status is an error, `DELETING`, or `DELETED` | detached |
| 6 | Nothing listed; status is `available` | detached if the pair was ever observed, otherwise undetermined |
| 7 | Anything else, such as `detaching` or a stale `in-use` | undetermined |

Rule 3 precedes 4 to 6 because the backend emits an empty entry when it cannot match an attachment to a server, so that entry could be the recorded pair. Sharing the function prevents refresh from dropping an attachment that Delete would still wait for. Waiting for `available` also matters because a stale `in-use` status would make an immediate re-attach fail with `409`.

The SDK waiter was rejected because it misses `ERROR`, cannot check size or attachments, and does not retry transient errors.

### 5. Server-scoped attach and detach; volume-scoped reads

Attach and detach call `Servers().Get(server_id)` and then `Volumes().Attach/Detach(volume_id)`. The server-scoped detach cannot remove the volume from a different server, which the volume action could do.

Existence is always read from `Volumes().Get(volume_id).Attachments`. The server's volume list is not used because it reports an unavailable server as an empty list, which would be mistaken for drift.

Delete polls the classification: *detached* completes; *undetermined* keeps polling; *attached* sends one server-scoped detach, unless the status is already `detaching`, and then keeps polling. An unavailable original server therefore cannot block destroy once the volume has moved, and a pair that becomes identifiable late is still detached.

`404` from the server lookup or detach call is not trusted by itself, because Nova's disk list and Cinder's attachment list can briefly disagree; the waiter confirms that the pair is absent. This is why the change modifies the shared Delete idempotency requirement. For any other error, including `409`, the provider returns the error and keeps state, even if the pair disappears between the first read and the detach call. The next destroy resolves that race.

### 6. Persist state as soon as the platform accepts creation

After volume create returns an ID, or attach is accepted, state is written before waiting. A later error leaves a tainted resource that Terraform can clean up. If a created volume has disappeared, the next refresh removes it, so no extra post-failure lookup is needed.

For attachments, an absent pair on an `available` volume cannot distinguish "not visible yet" from "failed", and no backend guarantee bounds that delay. The provider therefore stores an `attach_unobserved` marker in private state together with the attachment as soon as the request is accepted. It clears the marker the first time any create poll, refresh, or delete poll lists the pair, whatever the status. After that, disappearance is real evidence. The marker changes only rule 6 of the classification.

If Delete times out while undetermined, it fails and keeps state. The user's own lookup would show the same inconclusive data as the provider's, so the diagnostic must not suggest that an empty attachment list is enough. It advises retrying destroy later, and allows `terraform state rm` only after a platform administrator has verified, from the operation result, both that the original attach operation has terminated and that the pair does not exist. Termination alone is insufficient because a successful attach has also terminated.

Nova is expected to reserve the Cinder attachment before accepting the request, so the pair should normally be seen on the first poll and this path should be rare. The design does not rely on this. A time-based rule that treats prolonged `available` as failure was rejected because a late attach would then be unmanaged.

### 7. Check attachments before deleting a volume

Volume delete first reads the volume and refuses if any attachment is reported, including one without an identifiable server. Relying on the platform's rejection is unsafe: by then the snapshot schedules may be gone, and with a VRM snapshot the record of an attached volume would be removed. The check uses attachments rather than `status`, which can be stale. A small race with an external attach remains.

### 8. Timeouts

Both resources use a `timeouts` block with Go duration strings, matching `zillaforge_server` syntax: `create`, `update`, and `delete` for volumes; `create` and `delete` for attachments. Values are optional with a 10-minute default applied in code, and a validator requires a positive duration.

Unlike the server, changes are not ignored after creation. Users typically raise a timeout after a failure, so the new value must take effect. After import, adding a `timeouts` block shows a state-only update. The attachment therefore needs an `Update` method that only copies timeouts.

### 9. Data source filters on the client

The data source calls list once with `Detail: true` and filters locally, like `zillaforge_floating_ips`. This gives defined case rules rather than depending on database collation. The API applies no default page limit. Attachments without a server ID are omitted.

Attachment data is exposed only here. On `zillaforge_volume` it would become stale as soon as an attachment resource ran later in the same apply.

## Risks / Trade-offs

- [Backend behavior was read from source, and deployed versions may differ] → Acceptance tests cover create, extend while available and attached, attach, move, detach, and delete.
- [Extending an attached volume depends on the storage backend] → Return the platform error and preserve state; document the limitation. The live success test runs only when `TF_ACC_VOLUME_EXTEND_IN_USE=1` declares that the environment supports it, and otherwise reports a skip. Loopback tests cover both outcomes.
- [Nova can accept an attach and fail later without an error status] → The attach times out and stays in state as tainted. If the pair was ever seen, destroy completes on its own; otherwise destroy may need the administrator verification described in decision 6.
- [An attachment entry without a server ID that never clears blocks destroy] → Fail at the timeout with the same guidance rather than guess.
- [`create_before_destroy` on an attachment attaches before detaching, which fails with `409`] → Document that it is unsupported for this resource.
- [A volume extended outside Terraform blocks planning until configuration is updated] → The diagnostic shows both sizes and the fix.
- [Deleting a volume also removes its snapshot schedules, possibly even when a later backend step fails] → Document it.
- [HTTP `404` means only that VPS does not return the volume in the current project, namespace, and credential scope; ownership checks also return `404`, and with VRM snapshots the physical volume remains until backend GC] → Keep the existing `404` drift contract, document its scope, and run cleanup checks with the same credentials that could read the objects before destroy.
- [Non-admin users see only their own volumes in the list API] → Document visibility.
- [A timed-out extension may still be running when the user retries] → Refresh first; if still in progress, the platform rejects the second request and state is preserved.

## Migration Plan

The change is additive. Existing volumes and attachments can be adopted through import. To roll back, users must first remove the new resources from state with `terraform state rm`, because older provider versions do not recognize them; platform objects are unaffected.
