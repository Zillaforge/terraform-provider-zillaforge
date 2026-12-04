# 003-keypair-data-resource Specification

## Purpose
Enables Terraform users to create, import, manage, and discover SSH keypairs used to access ZillaForge virtual machines.

## Requirements

### Requirement: Keypair lifecycle
The `zillaforge_keypair` resource MUST create uniquely named keypairs, accept a user-provided public key or generate a keypair when omitted, expose generated private key material only at creation as a sensitive value, support read/delete/import, and update only mutable metadata.

#### Scenario: Create with supplied public key
- **WHEN** a user applies a keypair with a valid public key
- **THEN** the platform creates the keypair and Terraform records its identifier, public key, and fingerprint

#### Scenario: Generate a keypair
- **WHEN** a user omits the public key
- **THEN** the platform generates a keypair and Terraform returns the private key as sensitive state

#### Scenario: Duplicate or invalid keypair
- **WHEN** a name already exists or the public key is invalid
- **THEN** creation fails without creating a duplicate and reports the API validation error clearly

#### Scenario: Import and replacement
- **WHEN** a user imports an existing keypair or changes an immutable attribute
- **THEN** Terraform reconstructs state from the keypair ID, or plans replacement for the immutable change

### Requirement: Keypair discovery and deletion warning
The keypair data source MUST query by either name or ID, list all keypairs when neither is supplied, reject simultaneous filters, and return not-found diagnostics. Deleting an in-use keypair MUST be allowed but MUST produce a Terraform warning.

#### Scenario: Query keypairs
- **WHEN** a user supplies no filter, a name, or an ID
- **THEN** the data source returns the corresponding list or a clear not-found diagnostic

#### Scenario: In-use deletion
- **WHEN** Terraform plans deletion of a keypair used by active instances
- **THEN** the plan contains a warning about possible access loss without blocking apply

### Requirement: Keypair external deletion drift handling
The `zillaforge_keypair` managed resource MUST remove itself from Terraform state without error when `Read` receives a confirmed HTTP `404` response, MUST treat a confirmed HTTP `404` during `Delete` as idempotent success, and MUST preserve state while returning error diagnostics for `401`, `403`, `400`, `409`, `5xx`, or network failures.

#### Scenario: Externally deleted keypair during refresh
- **WHEN** `zillaforge_keypair` `Read` queries a keypair that was externally deleted and VPS returns HTTP `404`
- **THEN** the provider removes the keypair from Terraform state without error

#### Scenario: Missing keypair during destroy
- **WHEN** `zillaforge_keypair` `Delete` targets a keypair that already returns HTTP `404`
- **THEN** `Delete` succeeds idempotently without returning an error diagnostic

#### Scenario: Non-not-found failure during keypair refresh or destroy
- **WHEN** `zillaforge_keypair` `Read` or `Delete` receives HTTP `401`, `403`, `503`, or a connection failure
- **THEN** the provider returns an error diagnostic and preserves the keypair in Terraform state
