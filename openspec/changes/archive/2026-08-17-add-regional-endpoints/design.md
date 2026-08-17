## Context

The provider currently resolves a single `api_endpoint` into one Cloud SDK client and shares its project-scoped client with all registered VPS and VRM resources and data sources. The existing provider migration specification defines endpoint configuration and SDK behavior. See `proposal.md` for motivation and the delta specification for the required external behavior.

## Goals / Non-Goals

**Goals:**

- Resolve API and identity endpoint URLs deterministically from one validated region and per-endpoint overrides.
- Make the correctly scoped client available to each operation category without sharing state across provider aliases.
- Keep existing explicit `api_endpoint` configurations functional while introducing `identity_endpoint`.
- Cover configuration precedence and endpoint routing with focused unit tests.

**Non-Goals:**

- Discovering region endpoints dynamically.
- Changing credential format, project identifier rules, or Terraform resource schemas.
- Adding regions beyond the three specified mappings.

## Decisions

### Centralize endpoint resolution in provider configuration

Use a single region-to-endpoints mapping in provider configuration after resolving provider configuration and environment fallbacks. Resolve each endpoint independently: an explicit endpoint wins, otherwise its value comes from the effective region. This prevents resources from duplicating regional mapping logic and supports a partial override.

Alternative considered: require users to set both endpoints for non-legacy regions. This avoids routing changes but makes normal regional use error-prone and does not meet the requested defaults.

### Represent API and identity clients separately in provider data

Construct and retain distinct clients or a typed provider-data wrapper that exposes API and identity service clients. Pass the API client to VPS and VRM registrations and the identity client to account, project, and permission registrations. A wrapper keeps the routing choice at provider configuration rather than requiring every resource to resolve endpoints.

Alternative considered: retain one client and mutate its base URL per operation. Mutable routing risks cross-resource and aliased-provider leakage and cannot safely support concurrent Terraform operations.

### Validate region before client initialization

Use a provider schema validator for allowed `region` values and retain configuration-time diagnostics as a defensive boundary when resolving defaults. Validate explicitly supplied endpoint URLs before attempting SDK initialization.

Alternative considered: let invalid region values fall through to an empty endpoint or SDK failure. This yields non-actionable network diagnostics instead of configuration feedback.

### Preserve endpoint environment-variable conventions

Continue the established `ZILLAFORGE_API_ENDPOINT` fallback for `api_endpoint`, and use `ZILLAFORGE_REGION` and `ZILLAFORGE_IDENTITY_ENDPOINT` as matching fallbacks for the new attributes. Provider configuration takes precedence over the corresponding environment value; endpoint environment values take precedence over region-derived defaults; resolved regional defaults are used only after both configuration and environment values are absent.

Alternative considered: make `region` override configured endpoint environment variables. This would violate the stated endpoint-override behavior and make automation less predictable.

## Risks / Trade-offs

- [The Cloud SDK may not expose separate API and identity client construction] -> Inspect the SDK interfaces before implementation; introduce an adapter only if needed and keep routing encapsulated in the provider package.
- [Existing custom `api_endpoint` configurations may expect all operations to use it] -> Preserve that endpoint for API operations; document that identity operations use the identity mapping unless `identity_endpoint` is also explicitly configured.
- [Acceptance tests can accidentally call real regional endpoints] -> Unit-test resolution and injected client construction, and use non-routable explicit endpoint overrides in error-path acceptance tests.
- [New identity resources may be added later] -> Define a typed provider-data contract so future registrations select identity routing explicitly rather than depending on endpoint defaults.

## Migration Plan

1. Release `region` and `identity_endpoint` as optional provider attributes while retaining `api_endpoint` as an optional override.
2. Existing configurations with `api_endpoint` continue to direct API operations to that URL; users that require identity operations at the same custom URL set `identity_endpoint` explicitly.
3. Configurations with no endpoint values move to the specified legacy URL through the `legacy` default.
4. If an implementation issue is found, users can explicitly configure both endpoints to restore a known routing configuration while the provider fix is released.
