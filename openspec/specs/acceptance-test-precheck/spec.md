# acceptance-test-precheck Specification

## Purpose

Provides shared precheck validation for ephemeral acceptance-test environments so missing credentials, endpoints, or cloud prerequisites are detected in one aggregated report before any live test executes.

## Requirements

### Requirement: Shared precheck engine validates auth, endpoints, and project connectivity in ordered stages

The system SHALL provide a shared engine that validates in three stages — local input completeness, project connectivity, then cloud prerequisites — reusing provider region and endpoint rules and JWT checks, aggregating all failures within the active stage.

#### Scenario: Auth and endpoint inputs are valid and project is reachable
- **WHEN** `ZILLAFORGE_API_KEY` is a non-empty JWT, exactly one project selector is set, region/endpoints resolve via provider rules, and `NewWithIdentityURL` + `Project()` authenticates successfully
- **THEN** the engine considers stage 1 and 2 passed and proceeds to cloud checks

#### Scenario: Multiple local inputs are invalid at once
- **WHEN** several local inputs are simultaneously invalid (e.g., non-JWT key, both project selectors set, invalid region and both endpoint URLs malformed)
- **THEN** the engine reports every failing local input together with remediation guidance and does not proceed to connectivity or cloud checks

#### Scenario: Local inputs pass but project lookup fails
- **WHEN** all local inputs are well-formed but `Project()` returns an error
- **THEN** the engine reports the connectivity failure with resolved endpoints and does not proceed to cloud checks

### Requirement: Ephemeral resource prerequisites are validated before live tests

The system SHALL validate cloud prerequisites only after stage 2, aggregating all missing ones before any `resource.Test`: flavors, volume types, and images. It SHALL NOT check networks or external-network wiring. SDK fetch errors SHALL be reported as fetch failures, not zero counts.

#### Scenario: All cloud prerequisites are present
- **WHEN** stage 2 has passed and flavors (>=1), volume types (>=1), and images with usable `sorted[0]` are present with all SDK calls succeeding
- **THEN** the precheck passes

#### Scenario: One or more cloud prerequisites are insufficient
- **WHEN** any prerequisite succeeds but is insufficient (e.g., zero flavors or `sorted[0]` not ready)
- **THEN** the engine emits one aggregated failure listing every unsatisfied item with observed vs required values and remediation

#### Scenario: Cloud prerequisite fetch fails
- **WHEN** an SDK `List` call returns a transport or API error
- **THEN** the engine reports that fetch failure separately with the underlying error, not as a zero count

#### Scenario: Project has no networks
- **WHEN** the full-suite precheck runs in a project with no networks and all other prerequisites are present
- **THEN** the precheck passes without requesting the network list

### Requirement: Conditional image-filter variables are treated as optional notices

The system SHALL treat `TF_ACC_IMAGES_REPOSITORY`, `TF_ACC_IMAGES_TAG`, `TF_ACC_IMAGES_TAG_PATTERN`, and `TF_ACC_IMAGES_TAG_SPECIAL` as optional notices. When none is set, filtered tests skip with a dynamically computed skip count. When any is set, only variables relevant to the selected `-run` filter are validated.

#### Scenario: Optional image-filter variables are unset
- **WHEN** none of the `TF_ACC_IMAGES_*` variables is set
- **THEN** the precheck emits an informational notice with the computed number of filtered image tests that will skip and does not fail

#### Scenario: Repository-only variable is set
- **WHEN** only `TF_ACC_IMAGES_REPOSITORY=A` is set
- **THEN** only `TestAccImagesDataSource_RepositoryOnly` is validated to have a matching `active`/`available` tag in that repository; the two repo+tag tests and pattern/special tests remain skipping without failure

### Requirement: Image-filter variables are validated by intersection and glob correctness

The system SHALL validate image-filter variables by the actual intersection each test queries, and report invalid globs as diagnostics. A repo+tag test requires the same tag in that repository, not merely each existing independently.

#### Scenario: Optional image-filter variables are set with inconsistent intersection
- **WHEN** `TF_ACC_IMAGES_REPOSITORY=A` and `TF_ACC_IMAGES_TAG=B` are both set but tag `B` does not exist in repository `A`
- **THEN** the precheck fails for `RepositoryAndTag` and `AttributeReference` naming the variables, requested values, and that no matching `active`/`available` image was found for that intersection

#### Scenario: Tag pattern variable contains invalid glob
- **WHEN** `TF_ACC_IMAGES_TAG_PATTERN` is set to an unparseable glob
- **THEN** the precheck fails with a diagnostic naming the variable, the invalid pattern, and how to fix it

#### Scenario: Targeted run validates only relevant filter variables
- **WHEN** `TESTARGS='-run=TestAccImagesDataSource_RepositoryOnly'` is used
- **THEN** only `TF_ACC_IMAGES_REPOSITORY` is validated, not `TAG`/`TAG_PATTERN`/`TAG_SPECIAL`

### Requirement: Full-suite and per-test precheck share one engine with well-defined caching

The system SHALL expose full-suite (`ZILLAFORGE_PRECHECK_GATE=1`) and per-test (`TestAccPreCheckWithRequirements`) entry points sharing one engine that caches successful SDK `List` results within a test-package process.

#### Scenario: Full-suite precheck without filter runs before any test
- **WHEN** `make testacc` is invoked without a `-run` filter, setting `ZILLAFORGE_PRECHECK_GATE=1` for the gate
- **THEN** the full-suite precheck executes once before any package's `TestAcc*` and on failure prevents the suite from proceeding

#### Scenario: Single-test run validates only declared prerequisites
- **WHEN** `make testacc TESTARGS='-run=TestAccKeypair...'` targets a test declaring only auth/project
- **THEN** only declared prerequisites are checked; unrelated missing ones do not cause failure

#### Scenario: Cached results prevent duplicate SDK calls within a package
- **WHEN** multiple tests in the same package declare overlapping prerequisites during one `go test` process
- **THEN** the engine reuses the first successful SDK `List` result for that endpoint/project key rather than re-querying, while fetch errors are not cached and concurrent callers deduplicate via a shared in-flight entry

### Requirement: Caching semantics distinguish success from fetch errors and isolate by endpoint

The system SHALL treat a successful empty list as a cacheable success, not cache fetch errors so the next declaration can retry, reuse the cached list across different thresholds, deduplicate concurrent declarations via a single in-flight entry sharing both success and error results, and isolate cache keys by projectID plus resolved endpoints. The full-suite gate runs in a separate `go test` invocation and does not warm per-package caches.

#### Scenario: Empty list is cacheable but error is not
- **WHEN** an SDK `List` succeeds with zero items and later a different threshold requires the same list, or an SDK call fails and is followed by another declaration of the same prerequisite
- **THEN** the empty success is reused without re-querying, while the failed fetch is retried

#### Scenario: Concurrent declarations share one in-flight fetch
- **WHEN** two tests concurrently declare the same prerequisite before its first fetch completes
- **THEN** only one SDK call is issued and both callers share its result, whether success or error

### Requirement: CI without credentials is not broken by the new precheck

The system SHALL NOT cause the CI `test` job running `TF_ACC=1 go test ./internal/provider/` without credentials to fail; that path retains its skip semantics because the full-suite gate is not activated without `ZILLAFORGE_PRECHECK_GATE`.

#### Scenario: CI runs provider tests without credentials and without the gate flag
- **WHEN** CI executes `TF_ACC=1 go test ./internal/provider/` with no API key or project and without `ZILLAFORGE_PRECHECK_GATE`
- **THEN** the gate does not run and existing `TestAcc*` skip behavior is preserved

#### Scenario: Gate flag is set but credentials are absent
- **WHEN** `ZILLAFORGE_PRECHECK_GATE=1` is set but no credentials are configured
- **THEN** the gate fails with `t.Fatalf` and an aggregated banner rather than silently skipping

### Requirement: Server async-creation test no longer depends on pre-existing security groups

The acceptance suite SHALL NOT require a pre-existing `zillaforge_security_groups` data-source entry for `TestAccServerResource_WaitForActiveFalse`; that test MUST self-provision its security group resource.

#### Scenario: Async server creation test runs in a clean project
- **WHEN** `TestAccServerResource_WaitForActiveFalse` executes in a project with no pre-existing security groups but with other prerequisites satisfied
- **THEN** the test creates its own `zillaforge_security_group` and proceeds without requiring an external security group

### Requirement: Acceptance tests create their own networks
Every acceptance test that needs a network SHALL create it as a managed `zillaforge_network` with a unique name, SHALL use distinct address ranges for networks within one test, SHALL remove its networks when it succeeds, and MUST NOT depend on networks that already exist in the project.

#### Scenario: Server test runs in a project without networks
- **WHEN** a server acceptance test runs in a project with no networks and its other prerequisites are satisfied
- **THEN** the test creates the networks it needs, attaches the server to them, and removes the server and then the networks

#### Scenario: Floating IP test
- **WHEN** an acceptance test binds a floating IP to a server
- **THEN** the server uses a network created by that test, and a network without external connectivity makes the test fail at the floating IP association

#### Scenario: Networks data source test
- **WHEN** an acceptance test expects `data.zillaforge_networks` to return a matching network
- **THEN** it creates a network and verifies by ID that matching queries return it and that queries with a different name or status do not

#### Scenario: Networks data source test without a match
- **WHEN** an acceptance test's only query uses a network name that does not exist
- **THEN** it creates no network and verifies that the result is empty

#### Scenario: Tests run in parallel
- **WHEN** several acceptance tests that need networks run at the same time in one project
- **THEN** each test uses its own networks

#### Scenario: Test does not wait for server deletion
- **WHEN** a test covers `wait_for_deleted = false` on a server attached to its own network
- **THEN** the test waits until the server's port is gone before the security group and network are removed

#### Scenario: Test fails before cleanup completes
- **WHEN** a test fails and its network cannot be removed
- **THEN** the remaining network can be identified as a test resource by its name

### Requirement: Image readiness is assessed on fixture-visible ordering

The system SHALL assess image readiness on fixture-visible ordering: VRM tags sorted by repository then tag (matching `SortTagsDeterministic`) requiring `sorted[0].Status` to be `active`/`available`.

#### Scenario: First sorted image is not ready but a later one is
- **WHEN** tags contain `repo-a:tag-a` with `queued` at `sorted[0]` and `repo-a:tag-b` with `active` at `sorted[1]`
- **THEN** the check fails and reports `sorted[0]` is not `active`/`available`, even though an `active` image exists elsewhere

#### Scenario: Images meet readiness criteria
- **WHEN** the `sorted[0]` tag is `active`/`available`
- **THEN** the check passes
