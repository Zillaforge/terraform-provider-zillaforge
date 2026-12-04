# 006-server-resource Specification

## Purpose
Defines Terraform lifecycle, networking, initialization, import, and asynchronous operation behavior for ZillaForge VPS server instances.

## Requirements

### Requirement: Server lifecycle and schema
The `zillaforge_server` resource MUST create, read, update, delete, and import VPS instances using a unique 1-255 character name, flavor ID, image ID, and at least one network attachment. It MUST support optional description, `keypair` ID, raw sensitive `password` and `user_data` (Base64-encoded once by the provider), per-attachment security groups, requested IPv4 address, and at most one primary attachment, with matching schema documentation and examples.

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
During `Read`, `zillaforge_server` MUST remove the server from Terraform state without error on a confirmed HTTP `404` or terminal `DELETED` status, MUST retain the server in state without error when its status is `DELETING`, and MUST return an error diagnostic without clearing `network_attachment` or state when server retrieval or NIC listing fails with a non-`404` error. During `Delete`, a confirmed HTTP `404` MUST succeed idempotently without polling.

#### Scenario: Externally deleted server during Read
- **WHEN** `zillaforge_server` `Read` receives HTTP `404` (from server retrieval or NIC listing) or status `DELETED`
- **THEN** the provider removes the server from Terraform state without returning an error diagnostic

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
