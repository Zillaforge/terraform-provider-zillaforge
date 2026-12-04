# Spec Delta

## ADDED Requirements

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
