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

### Requirement: Security group structured drift and conflict handling
The `zillaforge_security_group` managed resource MUST classify HTTP `404` and HTTP `409` responses using structured HTTP status codes rather than error-message substring matching: `Read` MUST remove state only on confirmed HTTP `404`, `Delete` MUST succeed idempotently only on confirmed HTTP `404`, and `Delete` MUST preserve the in-use conflict diagnostic and Terraform state on HTTP `409` as well as returning errors for `401`, `403`, `400`, `5xx`, or network failures.

#### Scenario: Confirmed HTTP 404 during security group Read or Delete
- **WHEN** `zillaforge_security_group` `Read` or `Delete` receives a confirmed HTTP `404` from VPS
- **THEN** `Read` removes the security group from state without error and `Delete` succeeds idempotently

#### Scenario: Non-404 error containing "404" text during security group Read or Delete
- **WHEN** `zillaforge_security_group` `Read` or `Delete` receives HTTP `400` or `500` whose message text contains `"404"` or `"not found"`
- **THEN** the provider returns an error diagnostic and preserves the security group in Terraform state

#### Scenario: Security group still in use during Delete
- **WHEN** `zillaforge_security_group` `Delete` receives HTTP `409` from VPS because instances still reference the group
- **THEN** the provider returns the `Security Group In Use` error diagnostic and preserves the security group in Terraform state
