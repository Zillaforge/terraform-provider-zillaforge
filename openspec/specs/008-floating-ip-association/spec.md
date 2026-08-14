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
Removing or nulling `floating_ip_id` MUST disassociate the address idempotently. Changing from one address to another MUST complete disassociation of the old address before associating the new one, without recreating the server or attachment. Destroying a server MUST disassociate all attached floating IPs first.

#### Scenario: Remove an association
- **WHEN** a user removes `floating_ip_id` or destroys the server
- **THEN** the address is disassociated, its device ID becomes empty, and Terraform waits for completion

#### Scenario: Swap addresses
- **WHEN** a user changes `floating_ip_id` to another available address
- **THEN** Terraform sequentially disassociates the old address and associates the new address, reporting any partial-update failure clearly

