# 009-network-resource Specification

## Purpose

Enables Terraform users to create, update, import, and delete ZillaForge project networks so that servers and the networks they attach to can be managed in one configuration.

## Requirements

### Requirement: Network creation
The `zillaforge_network` resource MUST create a project network from a required `name` and `cidr` and optional `description` and `gateway`, and MUST expose computed `id`, `status`, and `router_id`.

#### Scenario: Create with required attributes only
- **WHEN** a user applies a network with only `name` and `cidr`
- **THEN** the network is created, `id`, `status`, and the platform-assigned `gateway` and `router_id` are stored in state, and an immediate second plan shows no changes

#### Scenario: Create with all attributes
- **WHEN** a user applies a network with `name`, `cidr`, `description`, and `gateway`
- **THEN** every configured value is sent to the platform and stored in state unchanged

#### Scenario: Attach a server to a managed network
- **WHEN** a `zillaforge_server` references `zillaforge_network.example.id` in `network_attachment.network_id`
- **THEN** Terraform creates the network before the server and destroys the server before the network

### Requirement: Network creation failure
When creation fails or returns no network ID, the resource MUST store no network in state and MUST return an error containing the platform message, if any, and advice to check the project for a leftover network or router before retrying.

#### Scenario: Creation rejected by the platform
- **WHEN** the platform returns an HTTP `4xx`, whether before provisioning (caller is not a tenant administrator, quota exceeded) or after it started (router attachment fails)
- **THEN** state stays empty and the error contains the platform message and the leftover-resource advice

#### Scenario: Creation outcome is unknown
- **WHEN** creation ends in a timeout, connection failure, `5xx`, unreadable success response, or success response without a network ID
- **THEN** state stays empty and the error contains the leftover-resource advice

### Requirement: Platform-assigned optional values
When `gateway` or `description` is omitted, the resource MUST accept the platform's value without reporting drift, and removing either from configuration MUST keep the value of the existing network. A replacement network MUST NOT inherit omitted values from the old one.

#### Scenario: Gateway omitted
- **WHEN** a user omits `gateway` and the platform assigns one
- **THEN** state records the assigned gateway and later plans show no changes

#### Scenario: Optional value removed from configuration
- **WHEN** a user removes a previously configured `description` or `gateway` and changes nothing else
- **THEN** the plan shows no changes and the remote value is kept

#### Scenario: Optional value removed during an in-place update
- **WHEN** a user removes `description` or `gateway` and changes only `name`
- **THEN** the network is updated in place and the remote values of the removed attributes are kept

#### Scenario: Optional value removed while replacing
- **WHEN** a user changes `cidr` and removes `gateway` or `description` in the same change
- **THEN** the replacement is created without the removed values, state records the new network's own values, and the next plan shows no changes

### Requirement: Read-only router ID
The resource MUST expose the ID of the router attached to the network as a read-only `router_id`, null when there is none, and a change to it MUST NOT cause an update or replacement.

#### Scenario: Platform creates a router
- **WHEN** the platform creates a router for a new network
- **THEN** `router_id` contains that router's ID and later plans show no changes

#### Scenario: User sets router ID
- **WHEN** a configuration sets `router_id`
- **THEN** Terraform rejects the configuration because the attribute is read-only

#### Scenario: Network without a router
- **WHEN** a network has no router and the user changes only `name`
- **THEN** `router_id` is null and the network is updated in place

#### Scenario: Router changed between plan and apply
- **WHEN** a name-only update is planned and the network's router is detached outside Terraform before apply
- **THEN** the update succeeds and `router_id` reflects the current value

### Requirement: In-place metadata update
The resource MUST update `name` and `description` in place without changing the network ID.

#### Scenario: Update name and description
- **WHEN** a user changes `name`, `description`, or both
- **THEN** the existing network is updated and its `id` stays the same

#### Scenario: Omitted description changed outside Terraform during an update
- **WHEN** `description` is omitted, a name-only update is planned, and the remote description changes before apply
- **THEN** the update does not send a description, succeeds, and state records the current remote description

### Requirement: Replacement of immutable attributes
The resource MUST plan replacement when a configured `cidr` or `gateway` differs from the existing network.

#### Scenario: Change an immutable attribute
- **WHEN** a user changes the configured `cidr` or `gateway` to a different value
- **THEN** the plan shows the network being destroyed and recreated

#### Scenario: Configured value unknown for an existing network
- **WHEN** the configured `cidr` or `gateway` of an existing network is known only after apply
- **THEN** the plan shows a replacement

#### Scenario: Replace a network with an attached server
- **WHEN** a network is replaced using `create_before_destroy` while a managed server without a configured `ip_address` is attached to it
- **THEN** the new network is created, the server moves to it in place, and the old network is deleted once no ports block it

#### Scenario: Released ports still block the old network
- **WHEN** the server has moved to the new network but the platform rejects deletion of the old one with HTTP `409`
- **THEN** Terraform returns the platform message, and a later apply after the ports are cleaned up deletes the old network without changing the server or the new network

#### Scenario: Replace an attached network without create_before_destroy
- **WHEN** a network with an attached server is replaced using the default order
- **THEN** the platform rejects the deletion and the existing network stays in state

### Requirement: Network input validation
The resource MUST reject invalid known input before any network API write and MUST defer checks on values that are not yet known.

#### Scenario: Invalid CIDR
- **WHEN** `cidr` is not valid CIDR notation, is IPv6, or has host bits set such as `10.0.0.5/24`
- **THEN** validation fails with an error on `cidr`, and for host bits the error states the expected network address

#### Scenario: Invalid gateway
- **WHEN** `gateway` is not an IPv4 address or lies outside `cidr`
- **THEN** validation fails with an error on `gateway`

#### Scenario: Empty name or description
- **WHEN** `name` or `description` is set to an empty string
- **THEN** validation fails with an error on that attribute

#### Scenario: Value unknown during planning
- **WHEN** `cidr` or `gateway` depends on a value known only after apply
- **THEN** validation does not fail because of the unknown value

#### Scenario: Deferred value resolves to invalid input
- **WHEN** a value unknown during planning resolves to an invalid `cidr` or `gateway` during apply
- **THEN** Terraform reports the validation error and sends no create request

### Requirement: Network deletion
The resource MUST delete the network on destroy, MUST treat HTTP `404` as success, and MUST keep the network in state with an error diagnostic when the platform rejects deletion.

#### Scenario: Delete an unused network
- **WHEN** a user destroys a network with no attached devices or ports awaiting cleanup
- **THEN** the platform accepts the deletion and the network is removed from state

#### Scenario: Network already deleted
- **WHEN** the delete request returns HTTP `404`
- **THEN** destroy completes without error

#### Scenario: Network still in use
- **WHEN** the platform returns HTTP `409` because ports are still attached or being cleaned up
- **THEN** Terraform returns the platform message and the network stays in state

### Requirement: Network drift detection
On refresh, the resource MUST reflect remote attribute changes, MUST remove itself from state on HTTP `404` or status `DELETED`, MUST stay in state while status is `DELETING`, and MUST preserve state with an error diagnostic on any other failure.

#### Scenario: Network deleted outside Terraform
- **WHEN** refresh receives HTTP `404` or a network whose status is `DELETED`
- **THEN** the network is removed from state without error and the next plan proposes creating it

#### Scenario: Network is being deleted
- **WHEN** refresh receives a network whose status is `DELETING`
- **THEN** the network stays in state without error

#### Scenario: Name changed outside Terraform
- **WHEN** the remote `name` differs from configuration
- **THEN** the next plan shows an in-place update restoring the configured name

#### Scenario: Authentication or service failure
- **WHEN** refresh receives HTTP `401`, `403`, `400`, `5xx`, or a connection failure
- **THEN** Terraform returns an error diagnostic and state is unchanged

#### Scenario: Network missing only in the infrastructure layer
- **WHEN** refresh receives a network whose status is `ERROR`
- **THEN** the network stays in state with that status and no replacement is planned

### Requirement: Response identity check
The resource MUST reject a successful read, update, or import response whose network ID is empty or differs from the requested network, and MUST leave state unchanged.

#### Scenario: Empty or mismatched response
- **WHEN** a read, update, or import returns HTTP `200` with an empty body or a different network ID
- **THEN** Terraform returns an error diagnostic and state is unchanged

### Requirement: Network import
The resource MUST support import by network ID, MUST populate every attribute from the platform, and MUST reject the project's default network.

#### Scenario: Import an existing network
- **WHEN** a user imports an existing network ID with matching configuration
- **THEN** all attributes are stored in state and the next plan shows no changes

#### Scenario: Import a missing network
- **WHEN** a user imports a network ID that returns HTTP `404`
- **THEN** the import fails with an error and state stays empty

#### Scenario: Import the default network
- **WHEN** a user imports the project's default network
- **THEN** the import fails, state stays empty, and the error explains that the platform does not allow projects to modify it and points to `data.zillaforge_networks`
