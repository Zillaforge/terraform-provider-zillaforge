# 006-server-resource Specification

## Purpose
Defines Terraform lifecycle, networking, initialization, import, and asynchronous operation behavior for ZillaForge VPS server instances.

## Requirements

### Requirement: Server lifecycle and schema
The `zillaforge_server` resource MUST create, read, update, delete, and import VPS instances using a unique 1-255 character name, flavor ID, image ID, and at least one network attachment. It MUST support optional description, `keypair` ID, raw sensitive `password` and `user_data` (Base64-encoded once by the provider), per-attachment security groups and requested IPv4 address, with matching schema documentation and examples.

#### Scenario: Create a server
- **WHEN** a user supplies valid flavor, image, network, and optional initialization settings (`keypair` ID, raw `password`, raw `user_data`)
- **THEN** Terraform sends `keypair` unchanged as `keypair_id`, Base64-encodes `password` and `user_data` once into `password` and `boot_script`, creates the VPS in the configured project, and records its ID, status, addresses, and creation timestamp

#### Scenario: Invalid dependency
- **WHEN** a referenced flavor, image, network, keypair, or security group is missing or incompatible
- **THEN** creation fails with a diagnostic identifying the invalid dependency

#### Scenario: Import and destroy
- **WHEN** a user imports a server ID or destroys a managed server
- **THEN** Terraform reconstructs the supported state from the API or removes the server according to the configured delete-wait behavior

#### Scenario: Documentation and examples match verified wire contract
- **WHEN** provider documentation is generated from `zillaforge_server` schema descriptions and example configurations
- **THEN** both attribute descriptions and rendered examples use keypair ID (not keypair name) and raw `password`/`user_data` strings without `base64encode()`

### Requirement: In-place updates and replacement
Name and description MUST update in place. Changes to immutable flavor, image, keypair, and user-data settings MUST require replacement; flavor resizing is out of scope and MUST produce a clear diagnostic or replacement guidance. Network and security group changes MUST follow the capability's supported update behavior and report unsupported changes explicitly.

#### Scenario: Update mutable attributes
- **WHEN** a user changes name or description
- **THEN** Terraform updates the existing VPS without recreation

#### Scenario: Change immutable compute or image setting
- **WHEN** a user changes image or attempts an unsupported flavor resize
- **THEN** Terraform clearly indicates replacement or that the operation must be performed outside this resource

### Requirement: Wait behavior and sensitive data
The resource MUST support `wait_for_active` and `wait_for_deleted`, both defaulting to true, configurable create/update/delete operation timeouts, state polling for transitional statuses, and sensitive treatment of user data or generated credentials. `wait_for_deleted = false` MUST remove Terraform state immediately after the delete API call without polling.

#### Scenario: Asynchronous create or delete
- **WHEN** a user sets the corresponding wait flag to false
- **THEN** Terraform returns after the API request without polling for final status and records the available state

#### Scenario: Timed-out transition
- **WHEN** a server remains transitional beyond its configured timeout
- **THEN** Terraform reports the timeout and last known status

### Requirement: Server external deletion drift handling
During `Read`, `zillaforge_server` MUST remove state without error on primary `Get` HTTP `404` or `DELETED`, MUST confirm via follow-up server `Get` before removing state on NIC-list `404`, MUST retain state without error during `DELETING`, and MUST return an error preserving `network_attachment` and state on non-`404` errors or empty/mismatched server payloads. During `Delete`, confirmed HTTP `404` MUST succeed idempotently without polling.

#### Scenario: Externally deleted server during Read
- **WHEN** `zillaforge_server` `Read` receives HTTP `404` from primary server retrieval or observes terminal status `DELETED`
- **THEN** the provider removes the server from Terraform state without returning an error diagnostic

#### Scenario: NIC listing returns HTTP 404 during Read and follow-up server Get confirms absence
- **WHEN** `zillaforge_server` `Read` receives HTTP `200` (non-`DELETED`, matching server ID) from primary server retrieval, NIC listing returns HTTP `404`, and an immediate follow-up server `Get` returns confirmed HTTP `404` or status `DELETED`
- **THEN** the provider removes the server from Terraform state without returning an error diagnostic

#### Scenario: NIC listing returns HTTP 404 during Read while server remains alive
- **WHEN** `zillaforge_server` `Read` receives HTTP `200` (non-`DELETED`, matching server ID) from primary server retrieval, NIC listing returns HTTP `404`, and an immediate follow-up server `Get` still returns HTTP `200` with a matching server ID and non-`DELETED` status (such as `ERROR`, `BUILD`, or `ACTIVE`)
- **THEN** the provider retains the server in Terraform state without error, preserves the prior `network_attachment` state and any retained inline floating IP cleanup candidates, and allows subsequent `terraform destroy` to invoke `Delete`

#### Scenario: NIC listing returns HTTP 404 during Read and follow-up server Get fails or returns invalid payload
- **WHEN** `zillaforge_server` `Read` receives HTTP `200` (non-`DELETED`, matching server ID) from primary server retrieval, NIC listing returns HTTP `404`, and the follow-up server `Get` fails with a non-`404` error (such as HTTP `401`, `403`, `503`, or a network failure) or returns HTTP `200` with an empty (`{}`) or mismatched server ID
- **THEN** the provider returns a `Read Error` diagnostic and preserves the prior Terraform state without removing the resource

#### Scenario: Server in DELETING transitional state during Read
- **WHEN** `zillaforge_server` `Read` receives HTTP `200` with status `DELETING`
- **THEN** the provider retains the server and its existing `network_attachment` in Terraform state without error

#### Scenario: NIC listing fails with non-404 error during Read
- **WHEN** `zillaforge_server` `Read` retrieves the server with HTTP `200` but NIC listing fails with HTTP `401`, `403`, `503`, or a network error
- **THEN** the provider returns an error diagnostic and preserves the prior Terraform state instead of overwriting `network_attachment` with an empty list

#### Scenario: Server already missing during Delete
- **WHEN** `zillaforge_server` `Delete` receives HTTP `404` from the platform delete endpoint
- **THEN** `Delete` completes idempotently without error and without waiting for deletion polling

### Requirement: Asynchronous server creation preserves state on unavailable NICs
`zillaforge_server` MUST reject `wait_for_active = false` combined with any `network_attachment.floating_ip_id` before creating the server. For valid `wait_for_active = false` creation, `Create` MUST preserve the created server ID and planned `network_attachment` when NIC listing is empty during `BUILD` (and persist the server ID before erroring on NIC failure), and `Read` MUST retain `network_attachment` while `BUILD` returns empty NICs.

#### Scenario: Reject wait_for_active = false combined with floating_ip_id
- **WHEN** a configuration sets `wait_for_active = false` and specifies a non-null `network_attachment.floating_ip_id`
- **THEN** Terraform rejects the configuration with a clear validation diagnostic before issuing server creation requests

#### Scenario: Async create when NIC list is empty during BUILD
- **WHEN** `zillaforge_server` creates a server with `wait_for_active = false` (no `floating_ip_id`) and NIC listing returns an empty list while the server is in `BUILD`
- **THEN** creation succeeds without plan/state inconsistency, records the created server ID with the planned `network_attachment` entries, and retains those attachments if a subsequent `Read` still sees `BUILD` with empty NICs

#### Scenario: Async create when post-creation NIC listing returns HTTP 401 or 503
- **WHEN** `zillaforge_server` creates a server with `wait_for_active = false` (no `floating_ip_id`) and subsequent NIC listing returns HTTP `401` or `503`
- **THEN** Terraform persists the created server ID and planned `network_attachment` in state before reporting the NIC retrieval error so the server is not orphaned

### Requirement: Delete polling distinguishes 404 from platform errors
When `wait_for_deleted` is enabled, server deletion polling MUST treat strictly a confirmed HTTP `404` from server status queries as completion, MUST fail immediately on non-transient client or authorization errors (`401`, `403`, `400`, `409`, request errors, or cancellation), and MUST NOT treat HTTP `200` (including `DELETED` status), `5xx`, or network errors as deletion completion.

#### Scenario: Delete polling receives HTTP 401 or 403
- **WHEN** `DELETE` returns accepted and subsequent status polling receives HTTP `401` or `403`
- **THEN** polling fails immediately with an error diagnostic and does not report the server as deleted

#### Scenario: Delete polling receives HTTP 200 with DELETED status
- **WHEN** `DELETE` returns accepted and subsequent status polling receives HTTP `200` with status `DELETED`
- **THEN** polling does NOT treat the server as deleted early and continues polling until confirmed HTTP `404` or timeout

#### Scenario: Delete polling receives HTTP 503 before HTTP 404
- **WHEN** `DELETE` returns accepted and status polling receives transient HTTP `503` responses followed later by HTTP `404` (or timeout)
- **THEN** polling does not complete on `503`, continues retrying until HTTP `404` confirms deletion or returns a timeout error if `404` is never observed

### Requirement: Post-create failure state persistence
Once server creation succeeds at the platform API and while the provider RPC remains active, `zillaforge_server` MUST preserve the created server identifier, bound active-state waiting (including its final server fetch) to `timeouts.create`, and persist server state before returning a create error on any subsequent failure (wait, FIP association, refresh, or NIC listing), omitting persistence only when a bounded post-wait check confirms HTTP `404`.

#### Scenario: Active-state wait fails while server still exists in platform
- **WHEN** server creation returns a server ID and active-state waiting fails due to `ERROR`, configured create timeout (`BUILD`), a stalled final post-wait `Get` exceeding `timeouts.create`, or a polling error while the parent RPC context remains live, and a bounded follow-up server `Get` on a child of the live parent context returns HTTP `200` with matching server ID
- **THEN** Terraform persists the server ID, the actual observed platform status (without fabricating `ERROR` on non-`ERROR` states), and planned `network_attachment` attributes as a tainted managed instance in state, returns a `Create Error` containing the server ID, and allows subsequent `terraform destroy` to delete the server to HTTP `404`

#### Scenario: Active-state wait fails and bounded post-wait check confirms HTTP 404
- **WHEN** server creation returns a server ID, active-state waiting fails, and the bounded follow-up server `Get` on the live parent context returns confirmed HTTP `404`
- **THEN** the provider omits state persistence for the vanished server and returns the `Create Error` diagnostic containing the server ID

#### Scenario: Active-state wait fails and bounded post-wait check returns a non-404 error or invalid payload
- **WHEN** server creation returns a server ID, active-state waiting fails, and the bounded follow-up server `Get` returns a non-`404` error (such as HTTP `503` or timeout) or an empty (`{}` with empty ID) or mismatched-ID server payload
- **THEN** the provider falls back to the saved initial create response without overwriting its ID with empty or nil, persists the server ID and planned `network_attachment` attributes as a tainted managed instance in state, and returns the `Create Error` diagnostic containing the server ID

#### Scenario: Inline floating IP association fails after server reaches ACTIVE
- **WHEN** active-state waiting succeeds and inline floating IP association fails on one or more network attachments (including partial association across multiple NICs)
- **THEN** the provider persists the created server state with observed or planned `network_attachment` entries and records all planned inline `floating_ip_id` cleanup candidates in provider private state before returning the error diagnostic containing the server ID

#### Scenario: Post-association server refresh fails or returns invalid payload
- **WHEN** inline floating IP association completes and the subsequent server `Get` refresh returns an error or an empty/mismatched-ID server payload
- **THEN** the provider retains the pre-refresh server response without overwriting it with nil or an empty ID, persists the server state, planned `network_attachment` entries, and inline floating IP cleanup candidates, and returns the refresh error diagnostic containing the server ID

#### Scenario: Post-create NIC listing fails
- **WHEN** server creation succeeds (with either `wait_for_active = false` or `wait_for_active = true`) and subsequent NIC listing returns an error
- **THEN** the provider persists the created server ID, planned `network_attachment` entries, inline floating IP cleanup candidates (when planned), and default security group private state (when `security_group_ids = []`) as a tainted instance before returning the `Create Error` diagnostic containing the server ID, allowing subsequent `terraform destroy` to clean up both inline FIPs and the server to HTTP `404`

#### Scenario: State mapping or write fails during post-create error handling
- **WHEN** mapping the created server or writing Terraform state fails while handling a post-create error
- **THEN** the provider appends the state persistence error diagnostics alongside the primary create error diagnostic and includes the created server ID in the error output so an operator can identify and delete the server manually

#### Scenario: Multi-server apply fails on one instance while sibling succeeds
- **WHEN** a Terraform configuration creates multiple `zillaforge_server` instances (for example via `count = 2`) where one instance reaches `ACTIVE` and another enters `ERROR` during active-state waiting
- **THEN** `terraform apply` exits non-zero, records the successful sibling as a normal (non-tainted) managed instance and the failed instance as tainted in `terraform.tfstate`, and a subsequent `terraform destroy` deletes both servers cleanly to HTTP `404`

#### Scenario: Parent RPC cancellation or abrupt process termination during post-create error
- **WHEN** the parent provider RPC context is canceled or the Terraform/provider process terminates abruptly during post-create waiting or error handling
- **THEN** state delivery and disk flushing are recognized as best-effort and not guaranteed across a canceled RPC or terminated process, leaving manual platform inspection and deletion as the residual recovery path

### Requirement: Network attachment order
On create, `zillaforge_server` MUST send NICs to VPS in `network_attachment` block order. `Read` MUST keep the attachment order recorded in state. Documentation MUST state that block order sets NIC order only at creation, that the guest operating system decides default routing, and that reordering the blocks of an existing server is not supported.

#### Scenario: Create with multiple attachments
- **WHEN** a user creates a server with two `network_attachment` blocks whose first network ID sorts after the second
- **THEN** the create request lists the NICs in block order, state records them in the same order, and a following plan is empty

### Requirement: State from versions with a primary attachment
`zillaforge_server` state written by earlier provider versions that contains `network_attachment.primary` MUST remain usable without manual state edits. Once `primary` is removed from the configuration, the next plan MUST NOT propose changes caused by the removed attribute.

#### Scenario: Upgrade with existing state
- **WHEN** state from an earlier version contains `primary` values, the configuration no longer sets `primary`, and the server is otherwise unchanged
- **THEN** planning succeeds and proposes no changes

#### Scenario: Configuration still sets primary
- **WHEN** a configuration sets `primary` in a `network_attachment` block
- **THEN** validation fails with an unsupported argument error naming `primary`, before any VPS request is sent
