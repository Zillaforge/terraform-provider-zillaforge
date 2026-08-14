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

