# 006-server-resource Specification

## Purpose
Defines Terraform lifecycle, networking, initialization, import, and asynchronous operation behavior for ZillaForge VPS server instances.
## Requirements
### Requirement: Server lifecycle and schema
The `zillaforge_server` resource MUST create, read, update, delete, and import VPS instances using a unique 1-255 character name, flavor ID, image ID, and at least one network attachment. It MUST support optional description, keypair, base64-encoded sensitive user data, per-attachment security groups, requested IPv4 address, and primary-interface selection, with at most one primary attachment.

#### Scenario: Create a server
- **WHEN** a user supplies valid flavor, image, network, and optional initialization settings
- **THEN** Terraform creates the VPS in the configured project and records its ID, status, addresses, and creation timestamp

#### Scenario: Invalid dependency
- **WHEN** a referenced flavor, image, network, keypair, or security group is missing or incompatible
- **THEN** creation fails with a diagnostic identifying the invalid dependency

#### Scenario: Import and destroy
- **WHEN** a user imports a server ID or destroys a managed server
- **THEN** Terraform reconstructs the supported state from the API or removes the server according to the configured delete-wait behavior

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

