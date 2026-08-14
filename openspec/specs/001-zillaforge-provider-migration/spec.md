# 001-zillaforge-provider-migration Specification

## Purpose
Defines the user-visible identity, configuration, authentication, and project-scoping behavior of the ZillaForge Terraform provider.
## Requirements
### Requirement: Provider identity and configuration
The provider MUST be recognized as `zillaforge`, expose an optional API endpoint with a production default, require a sensitive API key, and accept exactly one of `project_id` or `project_sys_code`. Explicit values MUST take precedence over the corresponding standard environment variables. The endpoint MUST be URL-valid when explicitly configured.

#### Scenario: Valid provider configuration
- **WHEN** a user configures `provider "zillaforge"` with an API key and exactly one project identifier
- **THEN** Terraform accepts the configuration and initializes an independent provider client for that instance

#### Scenario: Invalid project selection
- **WHEN** a user supplies both project identifiers or supplies neither
- **THEN** Terraform returns a diagnostic explaining that exactly one identifier is required

#### Scenario: Invalid or missing API key
- **WHEN** the API key is absent after environment fallback
- **THEN** configuration fails with a clear diagnostic before API operations are attempted

#### Scenario: Invalid endpoint
- **WHEN** an explicitly configured API endpoint is not a valid URL
- **THEN** configuration fails with a diagnostic identifying the endpoint format error

### Requirement: SDK-backed provider operations
The provider MUST initialize the ZillaForge SDK using the configured endpoint, credentials, and project context, and resources and data sources MUST use that client. Network and authentication failures MUST be returned as actionable diagnostics that preserve the final error and exhausted retry information.

#### Scenario: SDK initialization succeeds
- **WHEN** valid provider credentials and endpoint settings are supplied
- **THEN** resources and data sources can make API calls through the initialized SDK client

#### Scenario: Endpoint is unreachable
- **WHEN** SDK initialization or an API operation exhausts its retries because the endpoint cannot be reached
- **THEN** Terraform receives a diagnostic containing the retry count and final error

#### Scenario: Aliased providers
- **WHEN** a configuration declares multiple aliased provider instances for different projects
- **THEN** each alias maintains independent client state and project context

### Requirement: Provider observability and documentation
Provider lifecycle events MUST be logged with structured INFO fields, SDK operation details MUST be logged at DEBUG level, and every provider schema attribute MUST have a Markdown description; sensitive values MUST NOT be exposed in plan or logs.

#### Scenario: Documentation generation
- **WHEN** provider documentation is generated
- **THEN** all provider attributes have descriptions and the API key is marked sensitive

