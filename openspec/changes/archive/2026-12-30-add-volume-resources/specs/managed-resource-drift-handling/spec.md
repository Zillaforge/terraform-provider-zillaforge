# Spec Delta

## MODIFIED Requirements

### Requirement: Managed resource Delete idempotency
During destruction (`Delete`), every ZillaForge managed resource MUST treat an HTTP `404` response that confirms the managed object or relationship no longer exists as idempotent completion without returning an error diagnostic. For a resource representing a relationship between two platform objects, a `404` from the delete request alone is not confirmation; a follow-up lookup MUST establish that the relationship is absent.

#### Scenario: Resource disappears between Read and Delete
- **WHEN** `Read` succeeds with HTTP `200` and the subsequent `Delete` call returns HTTP `404` confirming that the managed object no longer exists
- **THEN** `Delete` completes without error and Terraform removes the resource from state

#### Scenario: Relationship endpoint returns 404 while the relationship is still reported
- **WHEN** deleting a relationship returns HTTP `404` but a follow-up lookup still reports the relationship
- **THEN** the provider keeps waiting until the relationship is absent, and returns an error preserving state if that is not confirmed within the timeout or the lookup fails
