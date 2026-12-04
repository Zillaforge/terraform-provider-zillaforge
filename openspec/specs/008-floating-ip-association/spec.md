# 008-floating-ip-association Specification

## Purpose
Extends server network attachments with declarative floating IP association and disassociation while preserving in-place server lifecycle management.

## Requirements

### Requirement: Associate floating IPs with network attachments
Each network attachment MAY specify one UUID-formatted `floating_ip_id`; each floating IP MUST be associated with at most one attachment. Associations MUST require an existing floating IP and an ACTIVE server, wait for completion by polling, and expose the association through attachment state and the floating IP device ID. The attachment MUST also expose the associated public address as a computed value.

#### Scenario: Associate during create or update
- **WHEN** a user specifies an available floating IP on a server network attachment
- **THEN** the server is created or updated in place and the floating IP becomes associated with that interface

#### Scenario: Association conflict
- **WHEN** the ID is invalid, already in use, or the server is not ACTIVE
- **THEN** Terraform fails immediately with a descriptive error and does not retry the association

### Requirement: Disassociate and swap floating IPs
Removing or nulling `floating_ip_id` MUST disassociate the address idempotently. Changing from one address to another MUST disassociate the old address before associating the new one without recreating the server. Before disassociating any inline floating IP during server `Delete` or `Update`, the provider MUST verify ownership via `Get`, MUST skip `404`, detached, or reassigned floating IPs without calling `Disassociate`, and MUST propagate non-`404` errors.

#### Scenario: Remove an association
- **WHEN** a user removes `floating_ip_id` or destroys a server whose floating IP is still attached to that server
- **THEN** the provider verifies ownership, disassociates the address (tolerating HTTP `404` if it disappears concurrently), and proceeds with the server update or deletion

#### Scenario: Swap addresses
- **WHEN** a user changes `floating_ip_id` to another available address
- **THEN** Terraform sequentially disassociates the old address (after ownership verification) and associates the new address, reporting any partial-update failure clearly

#### Scenario: Inline floating IP already deleted externally before server Delete or Update
- **WHEN** a server's state records an inline `floating_ip_id` whose lookup returns HTTP `404`
- **THEN** the provider skips disassociation without error and proceeds with deleting or updating the server

#### Scenario: Inline floating IP already detached externally before server Delete or Update
- **WHEN** a server's state records an inline `floating_ip_id` whose current `device_id` is empty
- **THEN** the provider skips calling `Disassociate` without error and proceeds with deleting or updating the server

#### Scenario: Inline floating IP reassigned to another server before server Delete or Update
- **WHEN** a server's state records an inline `floating_ip_id` whose current `device_type` is `"server"` and `device_id` belongs to a different server
- **THEN** the provider MUST NOT call `Disassociate` on that floating IP, treats the original server's association as cleared, and proceeds with deleting or updating the original server while leaving the other server's network undisturbed

#### Scenario: Floating IP ownership lookup encounters auth or service failure
- **WHEN** pre-disassociation floating IP lookup or disassociation receives HTTP `401`, `403`, `5xx`, or a network failure
- **THEN** the provider returns an error diagnostic and aborts the server deletion or update without losing Terraform state
