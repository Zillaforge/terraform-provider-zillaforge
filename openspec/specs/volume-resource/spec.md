# volume-resource Specification

## Purpose

Lets Terraform users manage the full lifecycle of VPS block storage volumes while protecting stored data from accidental replacement or deletion.

## Requirements

### Requirement: Volume schema and creation
The `zillaforge_volume` resource MUST require `name`, `type`, and `size` (whole GB, 1 to 2147483647), accept an optional non-empty `description`, and expose computed `id`, `status`, and `created_at`. Creation MUST complete only when the volume is available.

#### Scenario: Create a volume
- **WHEN** a user applies a volume with a valid name, type, and size
- **THEN** the volume is created in the configured project and state records its ID, observed status, size, and creation timestamp after it becomes available

#### Scenario: Invalid local values
- **WHEN** a configuration sets an empty `name`, `type`, or `description`, or a `size` outside 1 to 2147483647, including a value resolved only during apply
- **THEN** Terraform rejects it with an attribute diagnostic before any create or update request

#### Scenario: Platform rejects creation
- **WHEN** the platform rejects creation because of an unknown type, exceeded quota, or another error
- **THEN** Terraform returns the platform error and records no volume in state

### Requirement: In-place metadata update
Changing `name` or `description` to another non-empty value MUST update the existing volume without replacement, whether or not it is attached.

#### Scenario: Rename a volume
- **WHEN** a user changes `name` or `description`
- **THEN** the volume keeps its ID and data and state records the new value

### Requirement: Clearing a description is rejected
Removing a previously set `description` MUST be rejected at plan time with a diagnostic explaining that clearing is unsupported and how to proceed.

#### Scenario: Remove description from configuration
- **WHEN** state has a description and the configuration removes it
- **THEN** planning fails with a diagnostic on `description` and no update request is sent

### Requirement: Volume extension
Increasing `size` MUST extend the existing volume in place, and the update MUST complete only when the platform reports exactly the requested size and the volume is no longer in transition.

#### Scenario: Extend an available or attached volume
- **WHEN** a user increases `size` on a volume whose status is `available` or `in-use` and the storage backend supports extension in that status
- **THEN** the same volume is extended and state records the requested size without a follow-up plan difference

#### Scenario: Status settles before size is synchronized
- **WHEN** the platform reports a stable status while still reporting the old size after an accepted extension
- **THEN** the provider keeps waiting until the new size is reported or the update timeout expires

#### Scenario: Backend does not support extending an attached volume
- **WHEN** the platform rejects extension of an attached volume
- **THEN** Terraform returns the platform error, state keeps the last observed size, and the volume stays attached

#### Scenario: Volume becomes larger than requested
- **WHEN** polling observes a settled volume larger than the requested size because of a concurrent external extension
- **THEN** Terraform returns an error showing both sizes and state records the observed size

#### Scenario: Extension rejected after metadata was updated
- **WHEN** one apply changes metadata and size, the metadata update succeeds, and the extension fails
- **THEN** Terraform returns the extension error and state records the updated metadata with the last observed size, so a later apply retries only the remaining change

### Requirement: Shrinking is rejected
Decreasing `size` MUST be rejected at plan time and MUST NOT replace the volume.

#### Scenario: Decrease size
- **WHEN** a user sets `size` below the size in state
- **THEN** planning fails with a diagnostic on `size` and the volume is unchanged

#### Scenario: Volume was extended outside Terraform
- **WHEN** refresh observes a platform size larger than the configured size
- **THEN** planning fails with a diagnostic showing both sizes and directing the user to raise the configured size

### Requirement: Type change is rejected
Changing `type` on an existing volume MUST be rejected at plan time instead of replacing the volume. An explicitly tainted volume MUST be replaceable with a different type.

#### Scenario: Change type
- **WHEN** a user changes `type` on a volume that is not tainted
- **THEN** planning fails with a diagnostic stating that replacement destroys the data and describing the explicit procedure

#### Scenario: Explicit replacement with a new type
- **WHEN** a user taints a deletable volume and applies a configuration with a different `type`
- **THEN** the old volume is deleted and a new volume of the new type is created

### Requirement: Unsupported changes resolved during apply
When a value is not known until apply, the provider MUST enforce the same non-empty, size range, type-change, description-clearing, and shrink rules before sending any mutation request.

#### Scenario: Unknown value resolves to an empty string
- **WHEN** an initially unknown `name`, `type`, or `description` resolves to an empty string during create, or during an update that also changes another attribute
- **THEN** apply fails with a diagnostic on that attribute and no mutation request is sent

#### Scenario: Unknown value resolves to an unsupported change
- **WHEN** an update also changes `name` and an initially unknown `type`, `description`, or `size` resolves to a rejected change
- **THEN** apply fails with the corresponding diagnostic, no mutation request is sent, and state is unchanged

### Requirement: Volume deletion
Destroying a volume MUST request deletion only when the platform reports no attachments, and MUST complete only on confirmed HTTP `404` for the volume. The provider MUST NOT detach the volume or delete its snapshots to make deletion succeed.

#### Scenario: Delete an unattached volume
- **WHEN** a user destroys a volume that has no attachment or snapshots
- **THEN** the volume is deleted and removed from state after looking it up with the same credentials returns HTTP `404`

#### Scenario: Volume is attached
- **WHEN** the volume still reports any attachment when destroy runs
- **THEN** Terraform returns an error naming the attached servers, keeps the volume in state, and sends no delete or detach request

#### Scenario: Volume has snapshots
- **WHEN** the platform rejects deletion because the volume has snapshots
- **THEN** Terraform returns the platform error, keeps the volume in state, and sends no snapshot deletion request

#### Scenario: Volume is already gone
- **WHEN** the volume lookup or delete request returns HTTP `404`
- **THEN** destroy succeeds

### Requirement: Volume wait and timeouts
Volume create, extend, and delete MUST each have a configurable timeout, defaulting to 10 minutes. Waiting MUST match statuses case-insensitively, retry transient polling errors, and fail immediately on an error status during create or extend, on a non-transient polling error, or on cancellation.

#### Scenario: Timeout
- **WHEN** an operation does not finish within its timeout
- **THEN** Terraform returns an error naming the volume ID, the operation, and the last observed status

#### Scenario: Error status in any letter case
- **WHEN** create or extend polling observes `error`, `ERROR`, or an `error_*` status
- **THEN** waiting stops immediately with a diagnostic that includes the volume ID and any status reason

#### Scenario: Invalid timeout
- **WHEN** a configured timeout is not a positive duration
- **THEN** Terraform rejects the configuration with a diagnostic

#### Scenario: Change only timeouts
- **WHEN** a user changes only the timeouts
- **THEN** the new values are recorded and used by later operations without any volume mutation request

### Requirement: Failed creation remains managed
After the platform accepts volume creation, any later failure in the same operation MUST leave the volume ID recorded in state so the volume can be destroyed or replaced by Terraform.

#### Scenario: Wait fails after creation
- **WHEN** the platform returns a volume ID and waiting then fails or times out
- **THEN** Terraform returns an error containing the ID, records the volume as tainted, and a later destroy deletes it

### Requirement: Volume refresh and import
Refresh MUST record platform values for the volume. It MUST remove the volume from state only on HTTP `404` or status `DELETED`, and keep it for every other status. Import MUST accept a volume ID.

#### Scenario: Volume deleted outside Terraform
- **WHEN** refresh receives HTTP `404` or status `DELETED`
- **THEN** the volume is removed from state without error

#### Scenario: Volume is deleting or in error
- **WHEN** refresh observes `DELETING` or an error status
- **THEN** the volume stays in state with the observed status and no error

#### Scenario: Refresh fails
- **WHEN** refresh receives an authorization, conflict, server, or network error, or a response without the requested ID
- **THEN** Terraform returns an error and leaves state unchanged

#### Scenario: Import an existing volume
- **WHEN** a user imports an existing volume ID and uses a matching configuration
- **THEN** all attributes except timeouts are populated and no remote change is planned

#### Scenario: Import a missing volume
- **WHEN** a user imports an ID that does not exist
- **THEN** import fails with an error
