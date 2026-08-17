# 001-zillaforge-provider-migration Specification

## Purpose
Defines the user-visible identity, configuration, authentication, and project-scoping behavior of the ZillaForge Terraform provider.
## Requirements
### Requirement: Provider identity and configuration
The provider MUST be recognized as `zillaforge`, expose optional `region`, `api_endpoint`, and `identity_endpoint` configuration attributes, require a sensitive API key, and accept exactly one of `project_id` or `project_sys_code`. `region` MUST accept only `ai-cloud`, `ai-trust`, or `legacy`, and MUST default to `legacy` when not configured. The provider MUST use `ZILLAFORGE_REGION` and `ZILLAFORGE_IDENTITY_ENDPOINT` as environment-variable fallbacks for `region` and `identity_endpoint`, respectively; `api_endpoint` continues to use `ZILLAFORGE_API_ENDPOINT`. Explicit provider values MUST take precedence over their corresponding environment variables. Explicit endpoint values, whether set in provider configuration or resolved from environment variables, MUST take precedence over values derived from `region`, and explicitly configured endpoints MUST be URL-valid.

For an endpoint not explicitly configured, the provider MUST select its value from the effective region as follows:

| Region | API endpoint | Identity endpoint |
| --- | --- | --- |
| `legacy` | `https://api.trusted-cloud.nchc.org.tw` | `https://api.trusted-cloud.nchc.org.tw` |
| `ai-cloud` | `https://api.ai-cloud.iic.nchc.org.tw` | `https://api.central.iic.nchc.org.tw` |
| `ai-trust` | `https://api.ai-trust.iic.nchc.org.tw` | `https://api.central.iic.nchc.org.tw` |

#### Scenario: Default legacy configuration
- **WHEN** a user omits `region`, `api_endpoint`, and `identity_endpoint`
- **THEN** the provider uses `legacy` and resolves both endpoints to `https://api.trusted-cloud.nchc.org.tw`

#### Scenario: Region selects service endpoints
- **WHEN** a user sets `region` to `ai-cloud` or `ai-trust` without setting either endpoint
- **THEN** the provider resolves both endpoints using that region's endpoint mapping

#### Scenario: Region and identity endpoint are configured through environment variables
- **WHEN** `region` and/or `identity_endpoint` are omitted from provider configuration and `ZILLAFORGE_REGION` and/or `ZILLAFORGE_IDENTITY_ENDPOINT` are set
- **THEN** the provider uses those environment values before applying the legacy default or region-derived identity endpoint

#### Scenario: Provider configuration overrides region and identity endpoint environment variables
- **WHEN** a provider block sets `region` or `identity_endpoint` and the corresponding environment variable is also set
- **THEN** the provider uses the provider block value for that attribute

#### Scenario: Explicit endpoint overrides a regional default
- **WHEN** a user configures `region` and one or both endpoint attributes explicitly
- **THEN** each explicitly configured endpoint is used and each omitted endpoint is resolved from the selected region

#### Scenario: Invalid region
- **WHEN** a user configures a `region` other than `ai-cloud`, `ai-trust`, or `legacy`
- **THEN** Terraform returns a diagnostic identifying the allowed region values before API operations are attempted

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
- **WHEN** an explicitly configured API or identity endpoint is not a valid URL
- **THEN** configuration fails with a diagnostic identifying the endpoint format error

### Requirement: SDK-backed provider operations
The provider MUST initialize service clients using the resolved endpoints, credentials, and project context. VPS and VRM resources and data sources MUST use the API endpoint. Account, project, and other permission operations MUST use the identity endpoint. Network and authentication failures MUST be returned as actionable diagnostics that preserve the final error and exhausted retry information.

#### Scenario: API operations use the API endpoint
- **WHEN** a VPS or VRM resource or data source performs an operation
- **THEN** it sends the operation to the resolved API endpoint

#### Scenario: Identity operations use the identity endpoint
- **WHEN** the provider performs an account, project, or permission operation
- **THEN** it sends the operation to the resolved identity endpoint

#### Scenario: SDK initialization succeeds
- **WHEN** valid provider credentials and endpoint settings are supplied
- **THEN** resources and data sources can make API calls through the initialized SDK client

#### Scenario: Endpoint is unreachable
- **WHEN** SDK initialization or an API operation exhausts its retries because the endpoint cannot be reached
- **THEN** Terraform receives a diagnostic containing the retry count and final error

#### Scenario: Aliased providers
- **WHEN** a configuration declares multiple aliased provider instances for different projects
- **THEN** each alias maintains independent client state, endpoint resolution, and project context

### Requirement: Provider observability and documentation
Provider lifecycle events MUST be logged with structured INFO fields, SDK operation details MUST be logged at DEBUG level, and every provider schema attribute MUST have a Markdown description; sensitive values MUST NOT be exposed in plan or logs.

#### Scenario: Documentation generation
- **WHEN** provider documentation is generated
- **THEN** all provider attributes have descriptions and the API key is marked sensitive

