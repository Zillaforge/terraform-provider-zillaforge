## 1. Inventory And Traceability

- [x] 1.1 Inventory every legacy file under `specs/001-zillaforge-provider-migration` through `specs/008-floating-ip-association`, including contracts, research, plans, checklists, and status notes.
- [x] 1.2 Search repository documentation, CI configuration, and tooling for references to spec-kit paths, filenames, or commands and record required reference updates.
- [x] 1.3 Build a capability mapping table linking each legacy `spec.md` and supporting file to its corresponding change-local OpenSpec spec.

## 2. Requirement Reconciliation

- [x] 2.1 Compare the provider migration delta against its legacy schema, clarification, and contract details; resolve any omitted or contradictory observable requirements.
- [x] 2.2 Compare the flavor/network and image data-source deltas against legacy contracts and API research; confirm filters, result shape, ordering, pagination, and empty-result behavior.
- [x] 2.3 Compare the keypair and security-group deltas against legacy lifecycle, rule, import, validation, warning, and deletion behavior; resolve conflicts before archive.
- [x] 2.4 Compare the server, floating-IP, and association deltas against legacy schemas, API contracts, correction notes, and completion/status reports; explicitly resolve wait, update, association, and out-of-scope behavior.
- [x] 2.5 Update the eight change-local spec files with any approved externally observable requirements found during reconciliation, keeping implementation details out of the specs.

## 3. OpenSpec Validation

- [x] 3.1 Run OpenSpec validation for the change and correct all format, capability-path, requirement, and scenario errors.
- [x] 3.2 Review each requirement to confirm it uses normative language and has at least one `#### Scenario` with WHEN/THEN behavior.
- [x] 3.3 Confirm the change status reports proposal, all eight specs, design, and tasks as complete and that all artifact paths exist.

## 4. Canonical Migration

- [x] 4.1 Apply or archive the approved change into the repository's canonical OpenSpec specs location using the OpenSpec workflow.
- [x] 4.2 Validate the archived canonical specs and verify all eight legacy capability paths have corresponding canonical OpenSpec specs.
- [x] 4.3 Update or remove repository references to the spec-kit format after confirming they point to canonical OpenSpec artifacts.
- [x] 4.4 Decide whether the legacy `specs/` tree is retained as historical material or moved to an archive location, then remove only confirmed duplicates or obsolete spec-kit-only files.
- [x] 4.5 Run a final repository-wide OpenSpec validation and document the migration result and any retained historical sources.
