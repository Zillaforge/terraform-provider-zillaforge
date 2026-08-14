# 004-security-group-data-resource Specification

## Purpose
Provides declarative firewall security groups, rule management, discovery, import, and attachment references for ZillaForge virtual machines.
## Requirements
### Requirement: Security group lifecycle and rules
The `zillaforge_security_group` resource MUST support create, read, update, delete, import, and unique identifiers; optional description changes MUST be in place while name changes MUST require replacement. Rules MUST support inbound and outbound TCP, UDP, ICMP, and any-protocol traffic with valid ports and IPv4 or IPv6 CIDRs.

#### Scenario: Create and update rules
- **WHEN** a user applies a security group with valid rules, then adds, removes, or changes rules
- **THEN** the group is created or updated without recreating it and Terraform reflects the resulting rules

#### Scenario: Invalid rule
- **WHEN** a rule has an invalid protocol, port range, or CIDR
- **THEN** apply fails with a diagnostic identifying the invalid value

#### Scenario: Secure default
- **WHEN** a security group has no rules
- **THEN** it denies inbound and outbound traffic by default

### Requirement: Security group discovery and attachment behavior
The data source MUST query by name or ID, list all groups without filters, return rules and metadata, reject both filters together, and report missing groups. Groups MUST be referenceable by ID from servers; deletion MUST be blocked while attached to active instances.

#### Scenario: Discover a group
- **WHEN** a user queries by one filter or no filter
- **THEN** Terraform returns the matching group list, including rule details, or a clear not-found diagnostic

#### Scenario: Delete an attached group
- **WHEN** a user attempts to delete a group attached to active instances
- **THEN** deletion is rejected with the attached-instance information and the user must detach it first

#### Scenario: Multiple groups and stateful rules
- **WHEN** multiple groups are attached to one instance
- **THEN** matching allow rules are evaluated as a union and established return traffic is allowed automatically

