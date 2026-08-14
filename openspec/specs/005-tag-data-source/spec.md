# 005-tag-data-source Specification

## Purpose
Provides deterministic, read-only discovery of project image tags so VM resources can use stable image identifiers selected by repository and tag criteria.
## Requirements
### Requirement: Image tag discovery
The `zillaforge_images` data source MUST return an `images` list of computed objects containing `id`, `repository_name`, `tag_name`, `size` in bytes, `operating_system`, `description`, `type`, and `status`. It MUST support optional repository, exact tag, or glob tag-pattern filters, with exact tag and pattern filters mutually exclusive.

#### Scenario: Query image tags
- **WHEN** a user supplies repository, exact tag, pattern, or no filters
- **THEN** the data source returns all matching project-scoped image tags, or an empty list when there are no matches

#### Scenario: Exact repository and tag
- **WHEN** both repository and exact tag are supplied
- **THEN** the result contains exactly the unique repository:tag image and its ID

#### Scenario: Invalid filter combination
- **WHEN** a user supplies both an exact tag and a tag pattern
- **THEN** Terraform returns a validation diagnostic before querying the API

### Requirement: Stable image results
Image results MUST be obtained through the configured provider client, transparently handle pagination up to the server-enforced maximum, and be sorted deterministically by repository name then tag name. API failures MUST produce diagnostics while no-match results remain successful empty lists. The data source MUST support unfiltered global listing up to that server limit.

#### Scenario: Reference an image
- **WHEN** a resource references `data.zillaforge_images.example.images[0].id`
- **THEN** Terraform exposes the tag ID suitable for VM creation

