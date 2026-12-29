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
- **WHEN** a security group has no user-configured rules
- **THEN** inbound and outbound traffic are denied by default except for the mandatory VPS system-managed egress rules (cloud-init metadata `tcp/80` to `169.254.169.254/32` and DHCP `udp/67-68` to `0.0.0.0/0`), and Terraform state records no user `ingress_rule` or `egress_rule` blocks

### Requirement: Security group discovery and attachment behavior
The data source MUST query by name or ID, list all groups without filters, return all rules returned by VPS detail APIs (including mandatory VPS system-managed rules when present) and metadata, reject both filters together, return an empty list when a `name` filter matches no groups, and report a clear diagnostic when an `id` query fails or is not found. Groups MUST be referenceable by ID from servers; deletion MUST be blocked while attached to active instances.

#### Scenario: Discover a group
- **WHEN** a user queries by one filter or no filter
- **THEN** Terraform returns the matching group list including all ingress and egress rules returned by VPS detail APIs (both user-configured rules and mandatory VPS system-managed egress rules when present), returns an empty list for an unmatched `name` filter, or returns a clear error diagnostic for a missing `id`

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

### Requirement: VPS system-managed security group rules excluded from resource state and deletion
The `zillaforge_security_group` resource MUST identify the two mandatory VPS system-managed egress rules from the visible rule tuples returned by VPS detail APIs—cloud-init metadata (`egress`, `tcp`, port `80`, `169.254.169.254/32`) and DHCP (`egress`, `udp`, port `67-68`, `0.0.0.0/0`)—MUST exclude them from resource state during `Create`, `Read`, `Update`, and `Import`, and MUST NOT attempt to delete them during `Update`.

#### Scenario: Create security group with no user egress rules
- **WHEN** a user applies a `zillaforge_security_group` without any `egress_rule` blocks and VPS returns the two mandatory system-managed egress rules
- **THEN** apply succeeds without inconsistent-result errors, state contains no `egress_rule` entries, and a subsequent plan shows no changes

#### Scenario: Create and refresh security group with user egress rules
- **WHEN** a user applies a `zillaforge_security_group` with round-trippable user-configured `egress_rule` blocks (such as `any`/`all` to `0.0.0.0/0`) and VPS returns both user rules and the two system-managed egress rules
- **THEN** state contains only the user-configured `egress_rule` entries and subsequent refresh or plan shows no drift

#### Scenario: Update security group rules without deleting system rules
- **WHEN** a user adds, modifies, or removes user rules (including removing the last user `egress_rule`) on an existing `zillaforge_security_group` and all remote operations succeed
- **THEN** the provider deletes only non-system rules from VPS, issues zero delete requests for the two system-managed rules, creates the planned user rules, and produces a clean state matching the plan with no drift on the next plan

#### Scenario: Update ignores confirmed HTTP 404 when deleting a vanished user rule
- **WHEN** a non-system rule has already been removed out-of-band on VPS and its deletion during `Update` returns a confirmed HTTP `404`
- **THEN** the provider ignores that `404`, continues replacing the remaining user rules, creates the planned user rules, and completes with state matching the plan

#### Scenario: Update fails fast on unexpected non-404 user rule deletion error
- **WHEN** deleting a non-system rule during `Update` fails with a non-`404` error (such as HTTP `409` or `5xx`)
- **THEN** the provider returns an error diagnostic and stops without creating replacement rules, and once the remote fault is resolved a subsequent refresh/apply converges the security group to the configured rules

#### Scenario: Rule-only update with omitted description preserves existing non-empty description
- **WHEN** a security group has a non-empty description on VPS, the Terraform configuration omits `description`, and the user updates rules
- **THEN** the provider issues zero description `PUT` requests and preserves the existing non-empty description on VPS and in Terraform state

#### Scenario: Import existing security group
- **WHEN** a user imports an existing VPS security group that includes user rules (or no user rules) alongside the two mandatory system-managed egress rules
- **THEN** imported state contains only the user-configured rules (in VPS API order) and produces no changes on plan when the Terraform configuration omits the system-managed rules and matches the imported user rules' representation and order

### Requirement: Reject explicit declaration of VPS system-managed egress rules
The `zillaforge_security_group` resource MUST reject any configured `egress_rule` block that matches either mandatory VPS system-managed IPv4 rule—after normalizing protocol case, equivalent port-range syntax, and native IPv4 CIDR network masking (excluding native IPv6 and IPv4-mapped IPv6)—with an attribute error explaining that VPS automatically manages the rule, without modifying VPS resources.

#### Scenario: Reject explicit cloud-init metadata egress rule
- **WHEN** a configuration declares an `egress_rule` matching `tcp` (any case), port `80` or `80-80`, and native IPv4 destination CIDR `169.254.169.254/32`
- **THEN** validation fails with an attribute diagnostic targeting that `egress_rule` block explaining that the cloud-init metadata rule is automatically managed by VPS and must be removed from configuration

#### Scenario: Reject explicit DHCP egress rule
- **WHEN** a configuration declares an `egress_rule` matching `udp` (any case), port `67-68`, and native IPv4 destination CIDR normalizing to `0.0.0.0/0` (such as `0.0.0.0/0` or `192.0.2.7/0`)
- **THEN** validation fails with an attribute diagnostic targeting that `egress_rule` block explaining that the DHCP rule is automatically managed by VPS and must be removed from configuration

#### Scenario: Reject system rule resolved from unknown configuration values
- **WHEN** an `egress_rule` attribute or element is unknown during `ValidateConfig` and resolves at apply time (during `Create` or `Update`) to either mandatory VPS system-managed rule
- **THEN** apply fails with an attribute diagnostic targeting that `egress_rule` block without creating or modifying the target security group on VPS (no description update, no rule deletions, and no rule creations)

#### Scenario: Allow non-system rules with overlapping attributes
- **WHEN** a configuration declares an `ingress_rule` using `tcp/80` from `169.254.169.254/32` or `udp/67-68` from `0.0.0.0/0`, or an `egress_rule` with non-matching criteria such as `any/all` to `0.0.0.0/0`, `tcp/80` to `0.0.0.0/0`, `udp/67` to `0.0.0.0/0`, native IPv6 CIDRs, or IPv4-mapped IPv6 CIDRs such as `::ffff:169.254.169.254/128`
- **THEN** system-rule validation allows the rule to proceed to normal validation and management
