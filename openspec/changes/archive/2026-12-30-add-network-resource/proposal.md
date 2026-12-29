# Proposal

## Why

The provider can only discover existing networks through `data.zillaforge_networks`; users who need a new network for their servers must create it in the console or through the API and then look it up. Adding a managed `zillaforge_network` resource lets a single Terraform configuration own both the network and the servers attached to it.

## What Changes

- Add a `zillaforge_network` managed resource supporting create, read, in-place update, delete, and import by ID through the VPS network API.
  - User inputs: `name` (required), `cidr` (required), `description` and `gateway` (optional).
  - Computed outputs: `id`, `status`, `router_id` (the router the platform creates for the network), and `gateway` when it is omitted.
  - `name` and `description` update in place; changing `cidr` or `gateway` replaces the network, because the network update API accepts only name and description.
- Validate `name`, `description`, `cidr`, and `gateway` at plan time, including that `gateway` lies inside `cidr`.
- Follow the existing managed-resource drift contract for externally deleted networks and API failures.
- Add unit tests, offline Terraform CLI loopback tests, and acceptance tests for the resource, plus an example and generated documentation.
- Make every acceptance test that needs a network create it through `zillaforge_network` instead of using networks prepared in the project beforehand.
- Remove the network and external-network checks from the acceptance precheck, because no test depends on existing networks any more.

Out of scope: choosing or managing routers, network ports, QoS, ownership transfer, and any change to `data.zillaforge_networks`.

## Capabilities

### New Capabilities

- `009-network-resource`: Lifecycle, validation, import, and drift behavior of project networks managed through `zillaforge_network`.

### Modified Capabilities

- `acceptance-test-precheck`: existing networks and their external-network wiring are no longer checked before tests run; tests that need networks create and remove their own.

`managed-resource-drift-handling` already applies to every managed resource, and the network discovery requirements in `002-flavor-network-datasources` do not change.

## Impact

- **New code**: `internal/vps/resource/network_resource.go`, an IPv4 network CIDR validator and an IPv4 address validator in `internal/validators/`.
- **Changed code**: `internal/vps/model/network.go`, `internal/vps/helper/network.go`, resource registration in `internal/provider/provider.go`.
- **Tests**: new unit, loopback, and acceptance tests; `mockVPSAPI` in `internal/vps/resource/drift_test.go` gains network endpoints. Server, security group, and networks data source acceptance tests switch to self-created networks, and `internal/provider/test_precheck.go` and its tests lose the network requirements.
- **Docs**: `examples/resources/zillaforge_network/`, `docs/resources/network.md`, `CHANGELOG.md`, and the acceptance test section of `README.md`.
- **Dependencies**: none. `github.com/Zillaforge/cloud-sdk` v0.0.2 already provides network create, get, update, and delete.
- **Permissions**: the platform allows only tenant administrators to create networks, so acceptance tests that need a network now require tenant administrator credentials and free network and router quota. Floating IP tests also need the platform to connect new routers to an external network.
