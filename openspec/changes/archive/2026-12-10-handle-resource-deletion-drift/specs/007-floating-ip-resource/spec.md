# Spec Delta

## ADDED Requirements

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
