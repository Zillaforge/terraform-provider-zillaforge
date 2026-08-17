## 1. Configuration Resolution

- [x] 1.1 Inspect Cloud SDK client capabilities and identify the API and identity client construction paths required for routed provider operations.
- [x] 1.2 Add `region` and `identity_endpoint` provider schema and model attributes, including descriptions, `ZILLAFORGE_REGION` and `ZILLAFORGE_IDENTITY_ENDPOINT` fallbacks, and validation of the three allowed regions.
- [x] 1.3 Implement centralized endpoint resolution for `legacy`, `ai-cloud`, and `ai-trust`, with independent explicit overrides for API and identity endpoints and endpoint URL diagnostics.
- [x] 1.4 Update provider configuration logs and diagnostics to report non-sensitive effective region and endpoint routing context.

## 2. Client Routing

- [x] 2.1 Construct separate API and identity clients, or an equivalent typed provider-data wrapper, from the resolved endpoint values and credentials.
- [x] 2.2 Supply the API client to all VPS and VRM resources and data sources.
- [x] 2.3 Supply the identity client to account, project, and permission operations, preserving isolated client state for provider aliases.

## 3. Tests and Documentation

- [x] 3.1 Add unit tests for legacy default resolution, each regional mapping, `ZILLAFORGE_REGION` and `ZILLAFORGE_IDENTITY_ENDPOINT` fallbacks and precedence, partial endpoint overrides, invalid regions, and invalid endpoint URLs.
- [x] 3.2 Add client-construction or provider-data tests proving VPS/VRM operations receive API routing and identity operations receive identity routing.
- [x] 3.3 Update generated provider documentation and configuration examples for `region`, `api_endpoint`, and `identity_endpoint`.
- [x] 3.4 Run provider unit tests, documentation generation or validation, and the relevant acceptance tests without contacting unintended production endpoints.
