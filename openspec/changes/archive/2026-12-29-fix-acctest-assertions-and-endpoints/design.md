# Design

## Context

See `proposal.md` for motivation and scope. All three defects live purely inside acceptance test files (`internal/vps/data/*_test.go` and `internal/vps/resource/*_test.go`). The underlying provider behavior already conforms to existing specs (`001-zillaforge-provider-migration`, `002-flavor-network-datasources`, `003-keypair-data-resource`, and `006-server-resource`).

Key runtime facts verified from the codebase and `cloud-sdk v0.0.2`:
- `ZillaforgeProvider.Configure` (`internal/provider/provider.go:191-317`) resolves `region` (default `legacy`), `api_endpoint`, and `identity_endpoint` via `resolveEndpoints` (`internal/provider/provider.go:104-122`), which validates `region` first before filling any omitted endpoint defaults, and initializes the SDK via `cloudsdk.NewWithIdentityURL(apiEndpoint, identityEndpoint, apiKey)`.
- `cloudsdk.Client.Project(ctx, projectIDOrCode)` calls `c.IAM().Projects()` against `identityEndpoint` only. `FlavorDataSource.Read` and `NetworkDataSource.Read` call `d.client.VPS()` against `apiEndpoint` and emit diagnostics with details `"Failed to list flavors using SDK: %s"` and `"Failed to list networks using SDK: %s"`, respectively.
- `cloud-sdk v0.0.2` (`internal/http/client.go:69-72,134-144` and `internal/types/types.go:41-43,91-99`) retries safe methods only on retryable HTTP status codes (`429/502/503/504`). A TCP transport failure produces a status-zero `SDKError` (`SDK error: network error: <transport err>`) and returns immediately without retries.
- `KeypairResource.Create` (`internal/vps/resource/keypair_resource.go:132-140`) delegates public-key validation to the VPS API and wraps errors under summary `"Create Error"` with detail `"Unable to create keypair: %s"`.
- `ServerResource` (`internal/vps/resource/server_resource.go:583-776,1495-1584`):
  - Marks `status`, `ip_addresses`, `network_attachment.*.ip_address`, and `network_attachment.*.primary` as `Computed` (or `Optional`+`Computed`), so computed state updates observed during post-apply refresh do not trigger planned actions.
  - When `security_group_ids` is explicitly configured (as in `TestAccServerResource_WaitForActiveFalse`), `Read` retains the prior planned `network_attachment` and `security_group_ids` during `BUILD` while NICs or NIC security groups are empty, and reconciles against the API's observed `SGIDs` once populated (including in `ACTIVE`)—meaning incomplete or additional SGs returned by VPS will surface as a real plan diff.
- In `terraform-plugin-testing v1.11.0`, `TestStep.ExpectError` takes a single Go RE2 `*regexp.Regexp` and matches against the entire rendered Terraform CLI error output (which may contain multiple diagnostics separated by blank lines and line-wrapped detail paragraphs).

## Goals / Non-Goals

**Goals:**
- Ensure `TestAccFlavorDataSource_apiErrorHandling` and `TestAccNetworkDataSource_apiErrorHandling` reliably reach and verify each data source's `Read` transport-error diagnostic without port-1 assumptions, closed-port reuse races, or cross-diagnostic / line-wrap regex bugs.
- Ensure `TestAccKeypairResource_InvalidPublicKey` binds its invalid-public-key assertion directly to `KeypairResource.Create`'s detail diagnostic across both current and legacy VPS API message formats without masking unrelated errors or failing on line wraps.
- Ensure `TestAccServerResource_WaitForActiveFalse` restores the Terraform test harness's default no-op post-apply refresh plan check so clean async creation passes and real drift is reported rather than masked.

**Non-Goals:**
- Changing production provider behavior, schema, or SDK error wrapping.
- Fixing `zillaforge_security_group` default egress rule handling, introducing preflight tooling, or refactoring unrelated acceptance tests.

## Decisions

### Shared Paragraph-Bounded RE2 Pattern Construction (for `ExpectError`)

Because `resource.TestStep.ExpectError` requires a single `*regexp.Regexp` (and cannot run custom paragraph-splitting code before matching), each test constructs its regex from two composable RE2 fragments that preserve single-paragraph boundaries under both LF and CRLF while allowing any required token to begin a continuation line:

- **Intra-paragraph whitespace (`ws`)**:
  ```go
  const intraParagraphWS = `(?:[ \t]+|[ \t]*\r?\n[ \t]*)`
  ```
  Matches horizontal whitespace OR at most **one** line break (`\r?\n`) with optional surrounding spaces/tabs. Unlike `\s+`, it can never consume two newlines and therefore cannot cross an empty or whitespace-only blank line inside a required phrase.

- **Intra-paragraph gap (`gap`)**:
  ```go
  const intraParagraphGap = `[^\r\n]*(?:\r?\n[ \t]*[^\r\n \t][^\r\n]*)*(?:\r?\n[ \t]*)?`
  ```
  Matches arbitrary characters on the current line, followed by zero or more non-blank continuation lines (each required to contain at least one non-whitespace character `[^\r\n \t]`), followed by an optional single trailing line break and horizontal indent (`(?:\r?\n[ \t]*)?`). Because every required token that immediately follows `gap` begins with a non-whitespace character (`SDK`, `EOF`, `connection`, `invalid`, `parse`, `failed`):
  - A required token may start at the very beginning of a wrapped continuation line (e.g., `...SDK:\nSDK error...`, `...:\nEOF`, `Invalid Input[\ninvalid public key...]`).
  - Matching can never jump across an empty or whitespace-only blank line (`\n\n`, `\r\n\r\n`, `\n   \n`).

### Decision 1: Real IAM auth + test-owned accept-and-close loopback listener + paragraph-bounded SDK transport regex in `apiErrorHandling` tests

In both `TestAccFlavorDataSource_apiErrorHandling` (`internal/vps/data/flavor_data_source_test.go`) and `TestAccNetworkDataSource_apiErrorHandling` (`internal/vps/data/network_data_source_test.go`):
- Remove the hardcoded dummy `api_key` from the `provider "zillaforge"` block so the provider inherits valid IAM credentials (`ZILLAFORGE_API_KEY`), a valid `ZILLAFORGE_REGION` (default `legacy` — always validated by `resolveEndpoints` even when `ZILLAFORGE_IDENTITY_ENDPOINT` is explicitly set), an effective IAM endpoint matching those credentials, and exactly one project selector (`ZILLAFORGE_PROJECT_ID` or `ZILLAFORGE_PROJECT_SYS_CODE`) from the acceptance environment.
- Start a test-owned loopback TCP listener (`net.Listen("tcp", "127.0.0.1:0")`) whose accept loop immediately closes each incoming connection (`conn.Close()`), cleaned up via `t.Cleanup` (closing the listener and waiting for the accept goroutine to exit), and pass `api_endpoint = "http://<ln.Addr()>"` as the sole provider override.
  - `Provider.Configure` succeeds via IAM, while `FlavorDataSource.Read` / `NetworkDataSource.Read` immediately fails with a status-zero SDK transport error (`SDK error: network error: ... EOF` or `connection reset by peer`).
- Build each `ExpectError` regex from `intraParagraphWS` and `intraParagraphGap`, anchoring to each data source's own provider detail prefix and SDK transport marker:
  - Flavors: `(?i)` + `Failed<ws>to<ws>list<ws>flavors<ws>using<ws>SDK:` + `<gap>` + `SDK<ws>error:<ws>network<ws>error:` + `<gap>` + `(?:\bEOF\b|connection<ws>reset<ws>by<ws>peer|connection<ws>refused)`
  - Networks: `(?i)` + `Failed<ws>to<ws>list<ws>networks<ws>using<ws>SDK:` + `<gap>` + `SDK<ws>error:<ws>network<ws>error:` + `<gap>` + `(?:\bEOF\b|connection<ws>reset<ws>by<ws>peer|connection<ws>refused)`
- Store the compiled regexes in package-level vars in `internal/vps/data` test files and cover them with fast offline unit tests including:
  - Positive wrapped fixtures where `SDK` starts a continuation line and where `EOF` starts a continuation line (both LF and CRLF, with and without indentation).
  - Negative fixtures: unrelated errors, `EOF` embedded in another word (e.g., `MYEOF`), cross-diagnostic text separated by blank lines (`\n\n`, `\r\n\r\n`, `\n   \n`), and a blank line inserted **inside** a required phrase (e.g., `Failed to list\n\nflavors`, `SDK error:\n\nnetwork error:`, `connection\n   \nreset by peer`).

**Alternatives considered:**
- *Override both `api_endpoint` and `identity_endpoint` to an unreachable address while keeping the dummy `api_key`*: Rejected because `Provider.Configure` calls `sdkClient.Project()` against `identity_endpoint` first and aborts with `SDK Initialization Failed`, never exercising `FlavorDataSource.Read` or `NetworkDataSource.Read`.
- *Keep `http://127.0.0.1:1`*: Rejected because port 1 is an environmental assumption (firewall/OS behavior can vary) whereas a test-owned loopback listener guarantees deterministic failure locally.
- *Bind and immediately close an ephemeral port (`net.Listen` + `ln.Close()`)*: Rejected because closing the listener before running Terraform introduces a port reuse race. Keeping the listener open and closing accepted sockets owns the port for the test lifetime with zero reuse race.
- *Using `(?:[^\n]|\n[ \t]*\S)*` with `\s+`*: Rejected because `\n[ \t]*\S` consumes the first non-whitespace character of the continuation line (breaking when `SDK` or `EOF` begins a wrapped line) and `\s+` can cross blank lines within a required phrase.
- *Custom paragraph splitting in Go instead of `ExpectError`*: Not directly supported by `resource.TestStep.ExpectError` (which only accepts `*regexp.Regexp`), and `intraParagraphWS` + `intraParagraphGap` achieve the same single-paragraph guarantee cleanly within Go RE2.

### Decision 2: Paragraph-bounded keypair detail regex covering current and legacy invalid-key messages

In `TestAccKeypairResource_InvalidPublicKey` (`internal/vps/resource/keypair_resource_test.go`):
- Build `ExpectError` from the same `intraParagraphWS` and `intraParagraphGap` fragments, anchored directly to `KeypairResource.Create`'s detail prefix (`Unable to create keypair:`):
  - `(?i)` + `Unable<ws>to<ws>create<ws>keypair:` + `<gap>` + `(?:invalid<ws>public<ws>key|parse<ws>ssh<ws>public<ws>key|failed<ws>to<ws>generate<ws>fingerprint)`
- Cover the compiled regex with a fast offline unit test checking:
  - Positive fixtures for both current wrapped VPS CLI output (`HTTP 400 (code 11020001): Invalid Input[invalid public key: parse ssh public key failed: ssh: no key found]`) and legacy output (`failed to generate fingerprint`), including explicit fixtures where **each of the three alternatives** (`invalid public key`, `parse ssh public key`, `failed to generate fingerprint`) starts a continuation line (both LF and CRLF, e.g., `Invalid Input[\ninvalid public key]`).
  - Negative fixtures: generic `Create Error` from another resource, unrelated keypair errors (duplicate name, quota exceeded, HTTP 403), cross-diagnostic text separated by blank lines (`\n\n`, `\r\n\r\n`, `\n   \n`), and a blank line inserted **inside** a required phrase (e.g., `Unable to\n\ncreate keypair:`, `invalid\n\npublic key`, `failed to\n   \ngenerate fingerprint`).

**Alternatives considered:**
- *Allowing `(Create Error|Unable to create keypair).*`*: Rejected because `Create Error` is not resource-specific and unbounded `.*` can pair one diagnostic's summary with another diagnostic's detail.
- *Matching only `parse ssh public key failed`*: Rejected because older/legacy ZillaForge deployments that emit `failed to generate fingerprint` would break.

### Decision 3: Restore default no-op refresh plan check in `TestAccServerResource_WaitForActiveFalse`

In `TestAccServerResource_WaitForActiveFalse` (`internal/vps/resource/server_resource_test.go`):
- Remove `ExpectNonEmptyPlan: true` from Step 1 so the Terraform test harness enforces no planned resource actions on the post-apply refresh plan (computed state fields such as `status` or DHCP `ip_address` may still refresh without causing planned actions, while any genuine drift—such as incomplete or unexpected SGs returned once the NIC materializes—will properly fail the test and be reported).
- Keep the existing `data "zillaforge_security_groups" "test" {}` reference unchanged for now so this test remains independently verifiable before the separate `zillaforge_security_group` default egress-rule fix lands.
- Keep `TestCheckResourceAttrSet("zillaforge_server.test", "status")` instead of asserting `"BUILD"` so fast hypervisors that reach `"ACTIVE"` immediately do not introduce timing flakiness.
- Document the live fixture's four read-index prerequisites (`flavors[0]`, `images[0]`, `networks[0]`, and `security_groups[0]` must all exist, remain stable across reads, and form a compatible VM creation tuple).
- Document exact existing offline coverage: `TestDriftLoopback_AsyncServerCreate/valid_wait_for_active=false_BUILD_empty_NIC_->_refresh_BUILD_->_ACTIVE_with_zero_inconsistency` (`internal/vps/resource/drift_test.go:2119-2185`) uses explicit `primary = true` and fixed IDs, verifying planned `network_attachment` retention during `BUILD` via `terraform apply -refresh-only` and verifying a zero-diff `terraform plan -detailed-exitcode` after persisting `ACTIVE` with fully populated NIC data.

**Alternatives considered:**
- *Switch to `resource "zillaforge_security_group"` in this change*: Rejected because it couples verification of item #5 to unresolved provider bug #1 (`egress_rule` count mismatch).

## Risks / Trade-offs

- **[Live IAM prerequisite for `apiErrorHandling` tests]** → Because these tests now authenticate against IAM before failing on VPS `api_endpoint`, the acceptance environment must have a valid `ZILLAFORGE_API_KEY`, a valid `ZILLAFORGE_REGION` (default `legacy`, always validated by `resolveEndpoints` even when `ZILLAFORGE_IDENTITY_ENDPOINT` is explicitly set), an effective IAM endpoint matching those credentials, and exactly one project selector (`ZILLAFORGE_PROJECT_ID` or `ZILLAFORGE_PROJECT_SYS_CODE`). This is the same prerequisite already required by every other acceptance test in `internal/vps/data`.
- **[`TestAccServerResource_WaitForActiveFalse` live fixture assumptions]** → The test still indexes `flavors[0]`, `images[0]`, `networks[0]`, and `security_groups[0]` from data sources, so those four selections must exist, remain stable across reads, and be mutually compatible in the target project. Furthermore, because `security_group_ids` is explicitly configured, if the backend attaches extra or missing SGs once the server reaches `ACTIVE`, removing `ExpectNonEmptyPlan: true` will surface that as a real diff (intended behavior rather than a test defect).
- **[Loopback accept-and-close goroutine lifecycle]** → Ensure the helper closes the listener in `t.Cleanup` and waits for the accept goroutine to exit so no goroutines leak after the test completes.
