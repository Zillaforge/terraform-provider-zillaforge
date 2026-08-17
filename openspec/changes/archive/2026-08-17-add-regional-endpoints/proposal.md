## Why

The provider currently has one API endpoint, but ZillaForge deployments use different service endpoints by region and separate infrastructure operations from identity operations. Users need a supported, predictable way to select a regional deployment without manually configuring endpoints in the common case.

## What Changes

- Add an optional `region` provider parameter limited to `ai-cloud`, `ai-trust`, and `legacy`, defaulting to `legacy`.
- Split the provider endpoint configuration into optional `api_endpoint` and `identity_endpoint` parameters.
- Resolve default endpoints from the selected region when either endpoint is not explicitly configured.
- Route VPS and VRM resource and data-source operations through `api_endpoint`; route account, project, and other permission operations through `identity_endpoint`.
- Preserve explicit endpoint configuration as an override of the region-derived value.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `001-zillaforge-provider-migration`: Change provider configuration and SDK-backed operation requirements to support region-selected, independently overridable API and identity endpoints.

## Impact

- Provider schema, configuration resolution, diagnostics, logging, and generated documentation.
- SDK client initialization and the provider data supplied to VPS, VRM, and identity-oriented operations.
- Provider unit and acceptance tests covering endpoint selection, overrides, validation, and operation routing.
