## Context

The repository has eight numbered capability directories under `specs/`, each containing a spec-kit `spec.md` plus planning, research, contract, and checklist files. OpenSpec is configured as the repository's default workflow, but its canonical capability root and delta format are not yet populated. The proposal defines the target capability set; this design defines how to convert it without changing provider behavior.

## Goals / Non-Goals

**Goals:**

- Produce one valid OpenSpec delta file for each legacy capability, preserving externally observable requirements and clarified decisions.
- Separate normative behavior from implementation notes, API research, completion reports, and task checklists.
- Preserve the existing numbered capability paths to avoid losing traceability between legacy and converted specifications.
- Make the resulting artifacts reviewable and usable by OpenSpec validation, archive, and apply workflows.

**Non-Goals:**

- Do not edit Go code, Terraform schemas, generated documentation, or runtime behavior.
- Do not invent new provider functionality or resolve contradictions in legacy requirements beyond recording them for review.
- Do not delete legacy files during planning; cleanup is an implementation task after the converted specs are approved.

## Decisions

### Use change-local new capability deltas

Create `openspec/changes/convert-spec-kit-specs-to-openspec/specs/<numbered-capability>/spec.md` files as new capabilities, rather than `MODIFIED Requirements` deltas. The existing files are spec-kit documents, not OpenSpec main specs, so treating them as modified OpenSpec requirements would make archive matching unreliable. Each file therefore starts with `## Purpose` and uses `## ADDED Requirements`.

### Preserve paths and capability boundaries

Keep all eight numbered paths and one file per original capability. This preserves direct traceability and allows the implementation phase to archive or synchronize each capability without collapsing distinct resource/data-source contracts.

### Keep specs behavior-focused

Retain user-visible schema, lifecycle, validation, error, ordering, timing, security, and integration behavior. Move SDK method names, internal type names, file-by-file edits, and legacy planning status into design or tasks. Where legacy documents contain contradictions, tasks will call for explicit review rather than silently changing the contract.

### Treat legacy support files as migration inputs

During implementation, inspect `plan.md`, `data-model.md`, `research.md`, `contracts/`, `quickstart.md`, checklists, and status notes for details omitted from the concise delta specs. Map useful externally observable details into the canonical OpenSpec specs, map implementation choices into design/tasks, and mark obsolete spec-kit-only files for removal only after references and traceability are verified.

### Validate before cleanup

Run OpenSpec validation against the change before modifying legacy files. After any archive or synchronization operation, validate the resulting canonical specs and check that every legacy capability has a corresponding OpenSpec file and no broken references remain.

### Preserve legacy sources during migration

Retain the legacy `specs/` tree and `.specify/` tooling in this migration. Repository templates, scripts, prompts, and editor settings still reference the spec-kit workflow, and removing them would be an unrelated tooling change. The canonical OpenSpec tree will become the new source for OpenSpec workflows while the legacy tree remains traceable historical input until a separate cleanup decision is approved.

### Capability mapping

| Legacy capability | Legacy primary spec | Change-local OpenSpec delta | Supporting inputs |
|---|---|---|---|
| Provider migration | `specs/001-zillaforge-provider-migration/spec.md` | `openspec/changes/convert-spec-kit-specs-to-openspec/specs/001-zillaforge-provider-migration/spec.md` | `contracts/provider-config-schema.md`, `plan.md`, `research.md`, `data-model.md`, `quickstart.md`, checklist |
| Flavor/network data sources | `specs/002-flavor-network-datasources/spec.md` | `openspec/changes/convert-spec-kit-specs-to-openspec/specs/002-flavor-network-datasources/spec.md` | flavor/network contracts, `plan.md`, `research.md`, `data-model.md`, `quickstart.md`, checklist |
| Keypair resource/data source | `specs/003-keypair-data-resource/spec.md` | `openspec/changes/convert-spec-kit-specs-to-openspec/specs/003-keypair-data-resource/spec.md` | keypair contracts, `plan.md`, `research.md`, `data-model.md`, `quickstart.md`, checklist |
| Security group resource/data source | `specs/004-security-group-data-resource/spec.md` | `openspec/changes/convert-spec-kit-specs-to-openspec/specs/004-security-group-data-resource/spec.md` | security-group contracts, `plan.md`, `research.md`, `data-model.md`, `quickstart.md`, analysis, checklist |
| Image tag data source | `specs/005-tag-data-source/spec.md` | `openspec/changes/convert-spec-kit-specs-to-openspec/specs/005-tag-data-source/spec.md` | image contract, `plan.md`, `research.md`, `data-model.md`, `quickstart.md`, checklist |
| Server resource | `specs/006-server-resource/spec.md` | `openspec/changes/convert-spec-kit-specs-to-openspec/specs/006-server-resource/spec.md` | API/schema contracts, `plan.md`, `research.md`, `data-model.md`, quickstart, analysis, completion reports, checklist |
| Floating IP resource/data source | `specs/007-floating-ip-resource/spec.md` | `openspec/changes/convert-spec-kit-specs-to-openspec/specs/007-floating-ip-resource/spec.md` | SDK/API and Terraform schema contracts, `plan.md`, `research.md`, `data-model.md`, `quickstart.md`, checklist |
| Floating IP association | `specs/008-floating-ip-association/spec.md` | `openspec/changes/convert-spec-kit-specs-to-openspec/specs/008-floating-ip-association/spec.md` | association API contract, `plan.md`, `research.md`, `data-model.md`, `quickstart.md`, SDK corrections, implementation status, checklist |

## Risks / Trade-offs

- [Information loss during condensation] → Compare every converted capability against all legacy supporting documents during implementation and add omitted externally observable requirements before archiving.
- [Legacy contradictions become hidden] → Record conflicts as review tasks and do not delete source documents until the conflict is resolved or explicitly accepted.
- [Path expectations differ between tools] → Use the exact paths returned by OpenSpec instructions and verify with `openspec status` and `openspec validate`.
- [Cleanup removes useful history] → Preserve migration provenance in the change artifacts and remove only files confirmed to be spec-kit-only or duplicated.
- [Large multi-capability review] → Review and validate each capability independently, then run a repository-wide validation before archive.

## Migration Plan

1. Review the eight change-local delta specs against their corresponding legacy `spec.md` and supporting files.
2. Resolve any material requirement conflicts and update the delta specs before implementation.
3. Validate the change and, when approved, apply/archive it into the canonical OpenSpec specs location.
4. Update references and remove obsolete spec-kit-only artifacts only after the canonical files are verified.
5. Roll back by retaining the legacy `specs/` tree and reverting only the migration artifacts if validation or review fails; no runtime rollback is required.

## Migration Result

The eight canonical specs were archived into `openspec/specs/` on 2026-08-14 and passed repository-wide strict validation. The legacy `specs/` tree and `.specify/` tooling are retained as historical material because repository templates, scripts, prompts, and editor settings still reference the spec-kit workflow; no unrelated tooling cleanup was performed.
