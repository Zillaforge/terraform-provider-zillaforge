# volume-data-source Specification

## Purpose

Lets Terraform users discover existing VPS volumes and see which servers they are attached to, for reference by other configuration.

## Requirements

### Requirement: List volumes
The `zillaforge_volumes` data source MUST return a `volumes` list containing every matching volume visible to the configured credentials, sorted by ID. Each entry MUST include `id`, `name`, `description`, `type`, `size`, `status`, `created_at`, and `attachments`.

#### Scenario: No filters
- **WHEN** a user reads the data source without filters
- **THEN** all visible volumes in the project are returned in ascending ID order

#### Scenario: Volume without description or attachments
- **WHEN** a returned volume has no description and is not attached
- **THEN** its `description` is null and its `attachments` is an empty list

### Requirement: Filter volumes
The data source MUST support optional `id`, `name`, `status`, and `type` filters combined with AND. `id`, `name`, and `type` MUST match exactly and case-sensitively; `status` MUST match case-insensitively.

#### Scenario: Combine filters
- **WHEN** a user supplies more than one filter
- **THEN** only volumes matching every filter are returned

#### Scenario: Status letter case
- **WHEN** a user filters by `error` and the platform reports `ERROR`
- **THEN** the volume matches and its reported status is returned unchanged

#### Scenario: No match
- **WHEN** no volume matches, including when a filtered `id` does not exist
- **THEN** an empty list is returned without error

### Requirement: Report attachments
Each volume's `attachments` MUST list the ID and name of every identifiable server it is attached to, sorted by server ID.

#### Scenario: Attached volume
- **WHEN** a returned volume is attached to a server
- **THEN** `attachments` contains that server's `server_id` and `server_name`

#### Scenario: Unidentifiable attachment
- **WHEN** the platform reports an attachment without a server ID
- **THEN** that attachment is omitted and the volume is still returned

### Requirement: Report query failures
A failed volume query MUST return an error diagnostic and MUST NOT be reported as an empty list.

#### Scenario: Platform error
- **WHEN** the volume list request fails
- **THEN** the data source returns an error containing the platform message
