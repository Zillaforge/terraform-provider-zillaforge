# Spec Delta

## ADDED Requirements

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

## MODIFIED Requirements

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
