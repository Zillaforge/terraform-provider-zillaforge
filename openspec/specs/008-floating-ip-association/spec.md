# 008-floating-ip-association Specification

## Purpose
Extends server network attachments with declarative floating IP association and disassociation while preserving in-place server lifecycle management.

## Requirements

### Requirement: Associate floating IPs with network attachments
Each network attachment MAY specify one UUID-formatted `floating_ip_id`; each floating IP MUST be associated with at most one attachment. Associations MUST require an existing floating IP and an ACTIVE server, wait for completion by polling, and expose the association through attachment state and the floating IP device ID. The attachment MUST also expose the associated public address as a computed value.

#### Scenario: Associate during create or update
- **WHEN** a user specifies an available floating IP on a server network attachment
- **THEN** the server is created or updated in place and the floating IP becomes associated with that interface

#### Scenario: Association conflict
- **WHEN** the ID is invalid, already in use, or the server is not ACTIVE
- **THEN** Terraform fails immediately with a descriptive error and does not retry the association

### Requirement: Disassociate and swap floating IPs
Removing `floating_ip_id` MUST disassociate it idempotently, and changing it MUST disassociate the old FIP before associating the new one in place. On `Delete` (over state `floating_ip_id` ∪ private candidates) or `Update` (reconciling public state and private candidates, including before NIC deletion), the provider MUST verify ownership via `Get` (best-effort non-atomic), skip `404`/detached/reassigned FIPs, and propagate non-`404` errors.

#### Scenario: Remove an association
- **WHEN** a user removes `floating_ip_id` or destroys a server whose floating IP is still attached to that server
- **THEN** the provider verifies ownership, disassociates the address (tolerating HTTP `404` if it disappears concurrently), and proceeds with the server update or deletion

#### Scenario: Swap addresses
- **WHEN** a user changes `floating_ip_id` to another available address (including when prior delayed `Read` cleared the old `floating_ip_id` from public state while it remained in private cleanup candidates)
- **THEN** Terraform sequentially disassociates the old address (after ownership verification) and associates the new address, reporting any partial-update failure clearly

#### Scenario: Remove a NIC that has an inline floating IP
- **WHEN** an in-place `Update` removes a `network_attachment` whose floating IP is present in public state or retained private cleanup candidates
- **THEN** the provider runs ownership-checked floating IP disassociation BEFORE deleting the NIC and clears that network's private cleanup candidate only after disassociation and NIC deletion succeed

#### Scenario: Inline floating IP already deleted externally before server Delete or Update
- **WHEN** a server's state or retained cleanup candidates record an inline `floating_ip_id` whose lookup returns HTTP `404`
- **THEN** the provider skips disassociation without error and proceeds with deleting or updating the server

#### Scenario: Inline floating IP already detached externally before server Delete or Update
- **WHEN** a server's state or retained cleanup candidates record an inline `floating_ip_id` whose current `device_id` is empty
- **THEN** the provider skips calling `Disassociate` without error and proceeds with deleting or updating the server

#### Scenario: Inline floating IP reassigned to another server before server Delete or Update
- **WHEN** a server's state or retained cleanup candidates record an inline `floating_ip_id` whose current `device_type` is `"server"` and `device_id` belongs to a different server
- **THEN** the provider MUST NOT call `Disassociate` on that floating IP, treats the original server's association as cleared, and proceeds with deleting or updating the original server while leaving the other server's network undisturbed

#### Scenario: Floating IP ownership lookup encounters auth or service failure
- **WHEN** pre-disassociation floating IP lookup or disassociation receives HTTP `401`, `403`, `5xx`, or a network failure
- **THEN** the provider returns an error diagnostic and aborts the server deletion or update without losing Terraform state

### Requirement: Retain inline floating IP cleanup candidates across refresh and unrelated updates
The provider MUST record inline `floating_ip_id` cleanup candidates in private state on server `Create`, `ImportState`, pre-existing state `Read` seeding, and `Update` association attempts (persisted even on partial `Update` failure), MUST retain them across all `Read` refreshes and unrelated `Update` calls, and MUST clear a candidate only when `Update` explicitly disassociates it or deletes its NIC, or when the server is deleted or removed from state.

#### Scenario: Destroy refresh observes missing or incomplete NICs after partial association failure
- **WHEN** inline floating IP association fails partially on a multi-NIC server during `Create` and a subsequent `terraform destroy` runs `Read` while one or more NICs are missing or incomplete
- **THEN** the provider retains all planned inline `floating_ip_id` cleanup candidates in private state during `Read`, and `Delete` runs ownership-checked disassociation across the deduplicated union of state and private candidates before deleting the server

#### Scenario: Destroy refresh observes ACTIVE NICs with delayed floating IP visibility
- **WHEN** a server reaches `ACTIVE` and a subsequent `Read` observes all NICs present with `FloatingIP == nil` (delayed visibility)
- **THEN** `Read` MUST NOT clear the retained inline `floating_ip_id` cleanup candidates from private state, so a subsequent `Delete` still runs ownership-checked disassociation for every server-owned inline floating IP

#### Scenario: Existing pre-upgrade state or imported server initializes cleanup candidates
- **WHEN** an existing server created by an older provider version (absent private candidate key) undergoes `Read` before delayed NIC/FIP visibility overwrites public state, or a server with an inline floating IP is imported via `ImportState`
- **THEN** the provider additively seeds the observed inline `floating_ip_id` values into private state without discarding any existing candidates, so subsequent delayed `Read` and `Delete` still disassociate the server-owned floating IP

#### Scenario: Unrelated in-place update retains cleanup candidates even under delayed floating IP visibility
- **WHEN** a normal (non-tainted) server instance holding retained inline `floating_ip_id` cleanup candidates undergoes an unrelated in-place `Update` (such as changing only `name` or `description`) while `Read` reports `FloatingIP == nil` (delayed visibility) and authoritative platform inspection confirms the address already belongs to the target server's intended NIC (matching non-empty `PortID` or observed NIC without conflicting observations), followed by `terraform destroy`
- **THEN** `Update` checks for conflicting observed NIC/`PortID` evidence first, skips redundant association calls only when the intended NIC is authoritatively confirmed (treating candidate-only private state without NIC/`PortID` confirmation as ambiguous and never falsely skipping when attached to a different NIC on the same server), completes the in-place update without replacing the server, preserves the retained cleanup candidates intact, and `Delete` still disassociates any server-owned inline floating IP while skipping any floating IP reassigned to another server

#### Scenario: Partial Update association or post-association failure retains newly attempted candidates
- **WHEN** an in-place `Update` attempts to associate one or more new inline `floating_ip_id` values and fails partially during association, post-association server refresh, or NIC listing
- **THEN** the provider persists the attempted inline `floating_ip_id` candidates in private state alongside the returned error response so a subsequent `terraform destroy` (even under delayed FIP visibility) still disassociates any newly attached floating IP

#### Scenario: Explicit floating IP removal or replacement clears only the reconciled candidate
- **WHEN** an in-place `Update` explicitly disassociates a removed or replaced inline `floating_ip_id` (including hidden private candidates when public state was null and a supported mutable attribute such as `name` or `description` triggers `Update`) or removes its parent NIC
- **THEN** `Update` clears only the explicitly reconciled floating IP candidate from private state while retaining any other active inline floating IP candidates; if delayed `Read` cleared public `floating_ip_id` and only ignored runtime-only fields or no attributes changed so Terraform schedules a no-op, the retained candidate remains in private state until visibility recovers, a supported mutable `Update` runs, or `Delete` disassociates it
