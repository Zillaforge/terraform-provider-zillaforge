# 007-floating-ip-resource Specification

## Purpose
Enables Terraform users to allocate, release, import, update, and discover public floating IP addresses in the single available ZillaForge IP pool.

## Requirements

### Requirement: Floating IP resource
The `zillaforge_floating_ip` resource MUST allocate from the default pool without pool configuration, support optional name and description updates in place, release the address on destroy, and support import by ID. It MUST expose computed ID, IP address, status, and nullable device ID.

#### Scenario: Allocate and release
- **WHEN** a user applies or destroys a floating IP resource
- **THEN** a unique public address is allocated or released back to the pool

#### Scenario: Update metadata
- **WHEN** a user changes name or description
- **THEN** the existing floating IP is updated without reallocation

#### Scenario: Pool exhaustion
- **WHEN** no address is available during allocation
- **THEN** Terraform returns the API error message as-is

### Requirement: Floating IP discovery
The `zillaforge_floating_ips` data source MUST always return a `floating_ips` list, support optional ID, name, IP address, and status filters with AND semantics, sort results by ID, and return an empty list for no matches. Valid statuses are ACTIVE, DOWN, PENDING, and REJECTED.

#### Scenario: Filter floating IPs
- **WHEN** a user supplies any supported combination of filters
- **THEN** the data source returns the matching sorted list, including null or empty device IDs for unassociated addresses

#### Scenario: No matching address
- **WHEN** filters match no floating IP
- **THEN** the data source returns an empty list without an error

### Requirement: Floating IP external deletion drift handling and in-use protection
During `Read`, `zillaforge_floating_ip` MUST remove itself from Terraform state without error on a confirmed HTTP `404`. During `Delete`, `zillaforge_floating_ip` MUST invoke floating IP deletion directly without automatically disassociating active attachments, MUST treat a confirmed HTTP `404` as idempotent success, and MUST preserve state while returning error diagnostics on HTTP `400`, `409`, `401`, `403`, `5xx`, or network failures.

#### Scenario: Externally deleted floating IP during refresh
- **WHEN** `zillaforge_floating_ip` `Read` receives HTTP `404` from VPS
- **THEN** the provider removes the floating IP from Terraform state without error

#### Scenario: Floating IP disappears before Delete executes
- **WHEN** `zillaforge_floating_ip` `Delete` receives HTTP `404` from VPS
- **THEN** `Delete` succeeds idempotently without returning an error diagnostic

#### Scenario: In-use floating IP rejected during Delete
- **WHEN** `zillaforge_floating_ip` `Delete` targets a floating IP currently attached to an external VM and VPS returns HTTP `400` or `409`
- **THEN** the provider does NOT call `Disassociate`, returns the VPS error diagnostic, and retains the floating IP in Terraform state

#### Scenario: Auth or server failure during floating IP Read or Delete
- **WHEN** `zillaforge_floating_ip` `Read` or `Delete` encounters HTTP `401`, `403`, `503`, or a network failure
- **THEN** the provider returns an error diagnostic and preserves the floating IP in Terraform state
