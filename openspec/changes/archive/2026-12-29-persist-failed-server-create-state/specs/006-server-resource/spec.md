# Spec Delta

## MODIFIED Requirements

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

## ADDED Requirements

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
