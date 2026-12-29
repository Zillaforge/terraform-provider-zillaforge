# Spec Delta

## ADDED Requirements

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

## MODIFIED Requirements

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

## REMOVED Requirements

### Requirement: External-network prerequisite uses read-only network detail inspection per fixture
**Reason**: Floating IP tests create their own networks, so there is no existing network to inspect before the tests run.
**Migration**: None for provider users. Test authors declare a `zillaforge_network` in the fixture; missing external connectivity is reported by the floating IP association.

### Requirement: Image and network readiness is assessed on fixture-visible ordering
**Reason**: Tests no longer select existing networks by position, so network readiness and ordering are not prerequisites.
**Migration**: The unchanged image rules move to "Image readiness is assessed on fixture-visible ordering". Tests create the networks they need.
