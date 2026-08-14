## Why

The repository's eight provider capability specifications were generated with spec-kit and use a planning-oriented layout that OpenSpec cannot consume as canonical capability specs. Converting them now establishes one consistent, requirement-focused source of truth before further provider work is planned or implemented.

## What Changes

- Convert the eight numbered specifications under `specs/` into OpenSpec capability specifications while preserving their existing capability paths and requirements.
- Rewrite each capability's requirements and scenarios into OpenSpec delta format, separating normative behavior from research, plans, checklists, and implementation status notes.
- Preserve important decisions, API/schema contracts, edge cases, and acceptance intent from the existing documents without carrying over spec-kit metadata or generated structure.
- Define a repeatable mapping for legacy supporting documents so useful information is retained in the converted specs or design/tasks artifacts, while obsolete spec-kit-only files are identified for removal during implementation.
- Update repository documentation or references that point at the old spec-kit format, if any are discovered during implementation.

## Capabilities

### New Capabilities

- `001-zillaforge-provider-migration`: Canonical OpenSpec specification for provider identity and SDK configuration migration.
- `002-flavor-network-datasources`: Canonical OpenSpec specification for flavor and network data sources.
- `003-keypair-data-resource`: Canonical OpenSpec specification for keypair data/resource behavior.
- `004-security-group-data-resource`: Canonical OpenSpec specification for security group data/resource behavior.
- `005-tag-data-source`: Canonical OpenSpec specification for tag data source behavior.
- `006-server-resource`: Canonical OpenSpec specification for server resource behavior.
- `007-floating-ip-resource`: Canonical OpenSpec specification for floating IP resource behavior.
- `008-floating-ip-association`: Canonical OpenSpec specification for floating IP association behavior.

### Modified Capabilities

None. The current documents are legacy spec-kit inputs rather than existing OpenSpec capabilities; the conversion will introduce the canonical OpenSpec capability files.

## Impact

- Planning artifacts under `openspec/changes/convert-spec-kit-specs-to-openspec/` and canonical capability specs under the repository's OpenSpec specs location.
- Existing `specs/` documents and any repository references to their spec-kit-only files.
- Future OpenSpec validation, review, synchronization, and apply workflows; provider runtime code and public Terraform behavior are not changed by this planning-only proposal.
