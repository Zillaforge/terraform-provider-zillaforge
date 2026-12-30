# volume-attachment Specification

## Purpose

Lets Terraform users declare which server a volume is attached to, with safe ordering between attachment, detachment, and deletion of the volume or server.

## Requirements

### Requirement: Attach a volume to a server
The `zillaforge_volume_attachment` resource MUST require UUID `server_id` and `volume_id` and expose a computed `id` of the form `server_id/volume_id`. Creation MUST complete only when the volume is in use and attached to that server.

#### Scenario: Attach an available volume
- **WHEN** a user applies an attachment for an available volume and an existing server in the same project
- **THEN** the volume is attached without replacing the server or volume, and state records both IDs

#### Scenario: Multiple volumes on one server
- **WHEN** a configuration declares several attachments with different volumes and the same server
- **THEN** each attachment is managed independently

#### Scenario: Volume or server is not attachable
- **WHEN** the volume is already attached, the server is still building, or either does not exist
- **THEN** Terraform returns the platform error and does not take over, move, or remove an existing attachment

### Requirement: Attachment replacement
Changing `server_id` or `volume_id` MUST replace the attachment by detaching the old pair before attaching the new pair, without replacing the server or volume.

#### Scenario: Move a volume to another server
- **WHEN** a user changes `server_id`
- **THEN** the volume is detached from the old server, becomes available, and is attached to the new server with its data intact

### Requirement: Determine attachment state
Refresh and destroy MUST classify the recorded pair by the first matching rule: attached if the recorded server is listed; undetermined if any listed attachment has no server ID; detached if only other servers are listed; and, if nothing is listed, detached when the volume is `available`, deleting, deleted, or in an error status, otherwise undetermined. A missing volume means detached. The never-observed rule below is the only exception.

#### Scenario: Recorded server is listed with another server
- **WHEN** the volume lists both the recorded server and another server
- **THEN** the pair is attached

#### Scenario: Attachment without a server ID
- **WHEN** the recorded server is not listed and any attachment has no server ID, even if the volume is `available` or another server is also listed
- **THEN** the pair is undetermined

#### Scenario: Moved to another server
- **WHEN** at least one attachment is listed and every listed attachment identifies a server other than the recorded one, whatever the volume status
- **THEN** the pair is detached

#### Scenario: Detachment is not settled
- **WHEN** nothing is listed and the volume status is `detaching` or `in-use`
- **THEN** the pair is undetermined

### Requirement: Detach on destroy
Destroying an attachment MUST detach only the recorded volume from the recorded server, MUST send a detach request only while the pair is attached, and MUST complete only when the pair is detached. It MUST NOT delete the volume or server.

#### Scenario: Destroy only the attachment
- **WHEN** a user removes an attachment from configuration
- **THEN** the volume is detached and both the volume and server remain

#### Scenario: Destroy attachment, volume, and server together
- **WHEN** a user destroys a configuration in which the attachment references the volume and server resources
- **THEN** detachment completes before deletion of either resource begins

#### Scenario: Already detached
- **WHEN** the server, volume, or attachment no longer exists when destroy runs
- **THEN** destroy succeeds after confirming that the recorded pair is not attached

#### Scenario: Volume was moved outside Terraform
- **WHEN** the pair is detached because the volume is attached only to a different server when destroy runs, whether or not the recorded server is available
- **THEN** destroy succeeds without sending a detach request or changing the other attachment

#### Scenario: Detach is rejected
- **WHEN** the recorded pair is attached and the platform rejects detachment with an error other than HTTP `404`
- **THEN** Terraform returns the error and keeps the attachment in state

### Requirement: Attachment drift
Refresh MUST remove the attachment from state only when the pair is detached. It MUST keep the attachment without error while the pair is attached or undetermined, and MUST return an error preserving state when the lookup fails.

#### Scenario: Detached or moved outside Terraform
- **WHEN** refresh finds that a previously observed pair is detached
- **THEN** the attachment is removed from state without error and the next plan proposes creating it

#### Scenario: Volume deleted outside Terraform
- **WHEN** the volume lookup returns HTTP `404`
- **THEN** the attachment is removed from state without error

#### Scenario: Attachment is in transition
- **WHEN** the pair is still listed while attaching or detaching, or is undetermined
- **THEN** the attachment stays in state without error

#### Scenario: Destroy resumes after a timed-out detach
- **WHEN** a detach was accepted but timed out, and the next destroy refresh finds no listed attachments while the volume is still `detaching`
- **THEN** the attachment stays in state and deletion of the volume and server waits until the pair is detached

#### Scenario: Refresh fails
- **WHEN** the lookup returns an authorization, conflict, server, or network error, or a response without the requested volume ID
- **THEN** Terraform returns an error and leaves state unchanged

### Requirement: Attachment wait and failure handling
Attach and detach MUST each have a configurable timeout, defaulting to 10 minutes, and MUST retry transient polling errors. After an attach request is accepted, any later failure MUST leave the attachment recorded in state so that destroy can detach it.

#### Scenario: Attach accepted but waiting fails
- **WHEN** the platform accepts the attach request and waiting then fails or times out
- **THEN** Terraform returns an error containing both IDs, records the attachment as tainted, and a later destroy detaches the volume if it is attached

#### Scenario: Timeout
- **WHEN** attach or detach does not finish within its timeout
- **THEN** Terraform returns an error naming both IDs, the operation, and the last observed volume status

#### Scenario: Change only timeouts
- **WHEN** a user changes only the timeouts
- **THEN** the new values are recorded without a detach or attach request

### Requirement: Never-observed attachment remains managed
When an attach request was accepted but the recorded pair has never been listed, an `available` volume with no attachments MUST be classified as undetermined instead of detached. All other classification rules MUST apply unchanged.

#### Scenario: Attachment appears after failed creation
- **WHEN** creation fails after acceptance, a following destroy refresh does not list the pair, and the pair appears at any time before the delete timeout
- **THEN** the attachment stays in state through refresh and destroy detaches the volume

#### Scenario: Attach is known not to hold
- **WHEN** destroy finds the volume gone, attached only to other identified servers, or in an error status with no attachments
- **THEN** destroy succeeds without a detach request

#### Scenario: Attachment was observed and then disappeared
- **WHEN** the pair was listed at least once during creation or refresh and the volume later becomes `available` with no attachments
- **THEN** refresh or destroy treats the pair as detached and completes without manual action

### Requirement: Undetermined outcome on destroy
If the pair is still undetermined at the delete timeout, Terraform MUST return an error and keep the attachment in state. The diagnostic MUST name both IDs and the last status, and advise retrying destroy. It MUST allow manual state removal only after an administrator verifies both that the original attach operation has terminated and that the pair does not exist, and MUST say that an empty attachment list alone is not proof.

#### Scenario: Outcome cannot be determined
- **WHEN** every poll of one destroy classifies the pair as undetermined until the delete timeout
- **THEN** no detach request is sent, the attachment stays in state, and the error names both verification conditions and advises keeping the state and retrying while either is unknown

#### Scenario: Pair becomes undetermined after detach was requested
- **WHEN** a detach request was accepted and the pair is then undetermined until the delete timeout
- **THEN** the attachment stays in state and the error includes the same guidance

### Requirement: Attachment import
Import MUST accept `server_id/volume_id` and MUST succeed only when that pair is currently attached.

#### Scenario: Import an existing attachment
- **WHEN** a user imports a valid pair that is attached
- **THEN** state contains both IDs and a matching configuration plans no remote change

#### Scenario: Invalid or missing attachment
- **WHEN** the import ID is malformed or the pair is not attached
- **THEN** import fails with an error and records nothing

#### Scenario: Server system disk
- **WHEN** a user imports a server's system disk, which the platform does not expose as a volume
- **THEN** import fails with an error and records nothing
