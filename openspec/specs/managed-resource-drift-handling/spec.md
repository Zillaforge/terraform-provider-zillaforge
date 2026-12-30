# managed-resource-drift-handling Specification

## Purpose

Defines the cross-resource lifecycle contract for all ZillaForge Terraform managed resources when platform resources are externally deleted or mutated outside Terraform, ensuring safe drift reconciliation without masking authentication, conflict, or service errors.

## Requirements

### Requirement: Structured not-found classification
The provider MUST determine resource non-existence using the structured HTTP `404` status code from platform API error responses (including VPS error code `15000001`), rather than loose substring matching on arbitrary error text.

#### Scenario: Confirmed HTTP 404 response
- **WHEN** a platform API returns HTTP `404` (with or without VPS error code `15000001`)
- **THEN** the provider classifies the response as a confirmed not-found condition

#### Scenario: Non-404 error whose message contains "404"
- **WHEN** a platform API returns HTTP `400` or `500` whose message text happens to contain `"404"` or `"not found"`
- **THEN** the provider does NOT classify the response as not-found and treats it as a platform error

### Requirement: Managed resource Read drift reconciliation
During refresh (`Read`), every ZillaForge managed resource MUST remove itself from Terraform state without error on a confirmed HTTP `404` or confirmed terminal deleted state, MUST retain itself in state without error while in a transitional deleting state, and MUST preserve state while returning an error diagnostic for all other failures.

#### Scenario: Externally deleted resource during refresh or destroy
- **WHEN** `Read` queries a managed resource that returns HTTP `404` while another managed resource in the same state remains active
- **THEN** the missing resource is removed from Terraform state without error, the surviving resource remains in state, and subsequent destroy removes the surviving resource cleanly

#### Scenario: Resource in transitional deleting state during refresh
- **WHEN** `Read` queries a managed resource whose platform status is a transitional deleting state such as `DELETING`
- **THEN** the provider keeps the resource in Terraform state without error so subsequent destroy or polling can complete cleanup

### Requirement: Managed resource Delete idempotency
During destruction (`Delete`), every ZillaForge managed resource MUST treat an HTTP `404` response that confirms the managed object or relationship no longer exists as idempotent completion without returning an error diagnostic. For a resource representing a relationship between two platform objects, a `404` from the delete request alone is not confirmation; a follow-up lookup MUST establish that the relationship is absent.

#### Scenario: Resource disappears between Read and Delete
- **WHEN** `Read` succeeds with HTTP `200` and the subsequent `Delete` call returns HTTP `404` confirming that the managed object no longer exists
- **THEN** `Delete` completes without error and Terraform removes the resource from state

#### Scenario: Relationship endpoint returns 404 while the relationship is still reported
- **WHEN** deleting a relationship returns HTTP `404` but a follow-up lookup still reports the relationship
- **THEN** the provider keeps waiting until the relationship is absent, and returns an error preserving state if that is not confirmed within the timeout or the lookup fails

### Requirement: Non-not-found errors preserve Terraform state
During `Read` and `Delete` on any ZillaForge managed resource, the provider MUST return error diagnostics and MUST NOT remove resources from Terraform state when encountering HTTP `401`, `403`, `400`, `409`, `5xx`, context timeouts, or network connectivity failures.

#### Scenario: Expired credentials or authorization failure
- **WHEN** `Read` or `Delete` receives HTTP `401` or `403` from a platform service
- **THEN** the provider returns an error diagnostic and leaves Terraform state completely unchanged

#### Scenario: Platform outage or dependency conflict
- **WHEN** `Read` or `Delete` encounters HTTP `400`, `409`, `503`, timeout, or connection reset
- **THEN** the provider returns an error diagnostic and leaves Terraform state completely unchanged

### Requirement: Data sources and imports remain distinct from managed resource drift removal
ZillaForge data sources and managed resource `ImportState` operations MUST keep returning errors or empty discovery results per their own contracts when queried resources return HTTP `404`, and MUST NOT apply managed-resource silent state removal.

#### Scenario: Import targets a non-existent resource ID
- **WHEN** a user runs `terraform import` with a resource ID that returns HTTP `404`
- **THEN** Terraform fails the import with a clear error diagnostic instead of succeeding with empty state
