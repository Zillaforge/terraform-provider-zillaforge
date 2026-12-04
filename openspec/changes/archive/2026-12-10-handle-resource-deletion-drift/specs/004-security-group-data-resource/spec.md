# Spec Delta

## ADDED Requirements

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
