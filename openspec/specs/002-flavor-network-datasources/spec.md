# 002-flavor-network-datasources Specification

## Purpose
Provides read-only discovery of project flavors and networks so Terraform configurations can reference available infrastructure instead of hardcoding platform identifiers.
## Requirements
### Requirement: Flavor discovery
The `zillaforge_flavors` data source MUST return a non-null `flavors` list, support optional exact `name`, minimum positive `vcpus`, and minimum positive `memory` filters, combine filters with AND semantics, and expose computed `id`, `name`, `vcpus`, `memory`, `disk`, and `description` attributes. Optional `disk` and `description` values MAY be null or empty.

#### Scenario: Query and filter flavors
- **WHEN** a user queries flavors with zero or more supported filters
- **THEN** the data source returns every matching flavor, or an empty list when no flavor matches

#### Scenario: Reference a flavor
- **WHEN** a configuration reads `data.zillaforge_flavors.example.flavors[0].id`
- **THEN** Terraform exposes the matching flavor identifier for use by a resource

### Requirement: Network discovery
The `zillaforge_networks` data source MUST return a non-null `networks` list, support optional exact `name` and `status` filters, combine filters with AND semantics, and expose computed `id`, `name`, `cidr`, `status`, and `description` attributes. Optional `description` values MAY be null or empty.

#### Scenario: Query and filter networks
- **WHEN** a user queries networks with zero or more supported filters
- **THEN** the data source returns every matching network, or an empty list when no network matches

### Requirement: Data source reliability
Both data sources MUST use the configured provider client, handle API pagination, return actionable diagnostics for API failures, and document all schema attributes.

#### Scenario: API failure
- **WHEN** the provider client returns an authentication, network, or service error
- **THEN** the data source returns a Terraform diagnostic identifying the failure rather than treating it as an empty result

