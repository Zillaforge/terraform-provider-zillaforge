# Design

## Context

See proposal.md for motivation. The approach is shaped by the following facts, checked in cloud-sdk v0.0.2 and the `virtualplatformservice` source (0.5.7):

- The SDK exposes `VPS().Networks()` with `Create`, `Get`, `Update`, and `Delete`. It has no router module.
- `NetworkUpdateRequest` carries only `name` and `description`, both plain strings tagged `omitempty`, so an empty description is never sent. The API itself accepts pointers and could clear it.
- Create is synchronous: the response is read back after the subnet and router attachment are done. On failure the server attempts a rollback, but rollback errors are only logged, and the final read-back can fail after the network was committed. The SDK returns no ID with an error.
- All target deployments enable the server-side setting `network_bonding_mode` (confirmed by the project owner). In that mode the platform creates a router for each network, returns its ID as `router_id`, and rejects a caller-supplied `router_id` with HTTP `409`.
- When `gateway` is omitted, OpenStack picks one. CIDR input must already be a network address in current validator versions; otherwise OpenStack normalizes it.
- Delete removes the OpenStack network before returning `204`, then marks the record `DELETING`. A sync job (10 seconds by default) later finalizes it, after which `GET` returns `404`. Failure to delete the bonding router is logged by the server and not returned.
- A network deleted directly in OpenStack stays visible through the API with status `ERROR`.
- The SDK treats an empty `2xx` body as success and returns a zero-valued network.
- Projects can read their default network, but update and delete return `403`.
- Delete returns `409` both for ports still in use and for leftover server ports under five minutes old.

## Goals / Non-Goals

**Goals:**

- Match the structure of the existing VPS resources (model, helper, resource, registration).
- Never replace a network because of values the user did not configure.
- Cover the full lifecycle offline, so tests do not require platform credentials.
- Let the acceptance suite run in a project that has no networks.

**Non-Goals:**

- Changing cloud-sdk.
- Exposing other response fields (`nameservers`, `shared`, `bonding`, `is_default`, `subnet_id`). They can be added later without breaking users.
- Configurable timeouts, since no operation polls.

## Decisions

### Schema

| Attribute | Mode | Plan modifiers | Validation |
|---|---|---|---|
| `id` | Computed | `UseStateForUnknown` | - |
| `name` | Required | - | non-empty |
| `cidr` | Required | `RequiresReplace` | IPv4 network CIDR |
| `description` | Optional + Computed | - | non-empty |
| `gateway` | Optional + Computed | `UseStateForUnknown`, `RequiresReplaceIfConfigured` | IPv4, inside `cidr` |
| `router_id` | Computed | - | - |
| `status` | Computed | - | - |

### `router_id` is read-only

Every target deployment runs with `network_bonding_mode: true`, where a network and its router are created and deleted together and a supplied `router_id` always fails with `409`. Accepting it as input would only offer a guaranteed error. The provider never sends it. Alternative: Optional + Computed, to also support deployments with bonding off; none exist today, and widening the attribute later is not a breaking change.

It has no `UseStateForUnknown`, because the router of an imported non-bonded network can change between a saved plan and its apply, and a pinned value would then cause an inconsistent result.

### `RequiresReplaceIfConfigured` for `gateway`

`UseStateForUnknown` does nothing when the state value is null. If a network has no gateway, for example an imported one, a name-only edit would leave the planned `gateway` unknown, and plain `RequiresReplace` would destroy the network. `RequiresReplaceIfConfigured` ignores unconfigured attributes. A loopback test covers this case.

### Unknown immutable values plan a replacement

If a configured `cidr` or `gateway` on an existing network is unknown at plan time, the plan shows a replacement, as is usual in Terraform. Alternative: reject such plans. That would also block intentional changes made together with the upstream resource. The exposure is limited: the replacement is visible in the plan, the platform refuses to delete a network in use, and with `create_before_destroy` the new values are validated before anything is deleted. The remaining case, an unused network deleted before its new value proves invalid, is documented.

### Replacing a network with attached servers

The default order fails safely with `409`. The supported path is `lifecycle { create_before_destroy = true }`: `zillaforge_server` already adds the new NIC before removing the old one, so the server moves in place. This works only for attachments without a configured `ip_address`: when the network ID changes, the server resource plans that address as unknown and sends no fixed IP for the new NIC. Changing the server resource is out of scope; docs tell users to remove `ip_address` before the replacement. Both networks and their routers exist briefly, so quota must allow one extra of each. The example and docs show this, including a possible residual-port `409` that a later apply resolves.

### Omitted description keeps the remote value; empty string is rejected

Because the SDK drops empty descriptions, a plain Optional attribute would plan a removal that never happens and then fail with an inconsistent result. Optional + Computed keeps the remote value, and rejecting `""` turns a silent no-op into a clear error. The schema description documents this. The attribute deliberately has no `UseStateForUnknown`: during a name-only update the planned value is unknown, so the old description is not sent back and the response may differ from prior state. Alternative: change the SDK field to a pointer; that needs an SDK release and can be adopted later.

### New strict IPv4 validators

The existing `CIDR()` validator accepts IPv6 and host bits, which security group rules rely on, so it stays unchanged. A new validator parses with `netip.ParsePrefix`, requires IPv4, and requires the value to equal its masked form, reporting the expected value otherwise. This avoids an inconsistent result after apply. A small IPv4 address validator covers `gateway`. The `gateway`-in-`cidr` check lives in the resource's `ValidateConfig` and is skipped when either value is null, unknown, or already invalid.

### Shared mapping helper

One helper maps an SDK network to the resource model for create, read, and update, with empty `description`, `gateway`, and `router_id` becoming null. Separate request builders leave null and unknown values out of requests. Before mapping, the resource checks the returned ID: non-empty on create, equal to the requested ID on read, update, and import (before any state is written). Names are network-specific, because the generic `BuildCreateRequest` and `BuildUpdateRequest` in the helper package already belong to floating IPs.

### Import rejects the default network

`ImportState` fetches the network and rejects it when `is_default` is set, because later updates and deletes would always fail with `403`. The data source remains the way to reference it.

### `ERROR` networks stay in state

`ERROR` does not reliably mean the network is gone, so only `404` and `DELETED` remove it. Automatic recreation after direct OpenStack deletion is out of scope; users can run `terraform apply -replace`.

### Every failed create advises checking for leftovers

The status code cannot tell whether anything was provisioned: a Neutron `400` or `409` while attaching the router reaches the client as `4xx` after the router and network already exist, and cleanup failures are only logged. The hint is therefore added to every create error and to a success without an ID, worded as a possibility. Alternative: suppress it for known early rejections; that would require matching message text.

### No waiting on create or delete

Create returns the finished network, and `status` is informational. On delete, the OpenStack network is already gone when `204` is returned, so nothing depends on the remaining record cleanup. Alternative: poll until `404`, as servers do; this adds about one sync interval per network for no functional gain.

### Conflicts are reported, not retried

A `409` on delete may mean a server is still attached or leftover ports are being cleaned up; only the message text tells them apart. The provider returns the message and keeps state so the user can retry. Matching on message text is avoided, consistent with the drift-handling spec.

### Test layers

- **Unit**: validators, mapping, and request builders.
- **Loopback**: real Terraform CLI against `mockVPSAPI`, extended with network endpoints. The mock can assign a router (bonding) or none, assigns a gateway when omitted, and rejects deletion of in-use networks. New tests go in `network_resource_loopback_test.go`; the shared all-resources drift tests also gain a network.
- **Acceptance**: real platform, skipped without credentials.

### Acceptance tests create their own networks

Server, security group, and networks data source fixtures declare `zillaforge_network` resources and reference their IDs, replacing `data.zillaforge_networks.test.networks[N]`. A small shared test helper supplies unique names and random `/24` ranges, distinct within a test, because a server can attach to two of them. Ranges may repeat across tests, since each network has its own router; random choice only makes that unlikely. Multi-step tests generate these values once and reuse them in every step, so the network is not replaced between steps. Data source tests use `depends_on`, look for the created network by ID, and also query a different name and status to prove that each filter excludes it. Alternative: create networks through the SDK in a test helper; that would keep the fixtures from exercising the new resource and need separate cleanup code.

### Server fixtures wait for deletion

Most server fixtures set `wait_for_deleted = false`. With a managed network this would delete the network while the server still holds a port and fail with `409`, so these fixtures switch to `true`. `TestAccServerResource_WaitForDeletedFalse` must keep `false`; it gets a final step that removes only the server, keeps the security group and network, and polls the network's ports through the SDK, with a time limit, until the server's ports are gone. The earlier step records those port IDs by server ID, because the router's own port stays on the network and a leftover port may no longer name its server. The test framework then destroys both. If the test fails earlier, this step does not run and the network may remain; there is no separate cleanup code, and the `test-` prefix identifies what to delete. If live runs show leftover-port `409` errors in other tests too, they use the same final step. Alternative: retry `409` in the resource; rejected below for users, and tests should not change that.

### Network prerequisites leave the precheck

`RequireNetworks`, `RequireNetworksWithExternalNetwork`, the network list call, and the wiring checks are removed rather than left unused. The precheck stays read-only: it does not check the tenant administrator role or quota, which surface as create errors in the test. Under `network_bonding_mode`, missing project/namespace-default external-network configuration can fail bonding router creation during `POST /networks` itself, and a router created without external connectivity surfaces when floating IP association fails. Neither can be verified before the network exists without making network mutations.

## Risks / Trade-offs

- [Users cannot clear a description through Terraform] → Documented, with a clear validation error; fixable later with an SDK change.
- [A future deployment with bonding off could not choose a router] → `router_id` can become Optional + Computed later without breaking configurations.
- [Destroying a server and its network together may hit the leftover-port `409`] → State is kept, so a later destroy finishes the job.
- [A failed create may leave an unmanaged network or router] → The SDK does not retry create; the error tells the user to check the project, then import or delete what remains.
- [A deleted network may leave its bonding router behind, using quota] → Not visible to the provider; documented as a platform limitation.
- [Acceptance tests need a tenant administrator and free quota] → Documented in `README.md`, including the peak of `2 × PARALLEL + 1` networks and routers (two per server test, plus one from the data source package). Loopback tests cover the lifecycle without a platform.
- [The platform-created router may have no external network in some deployments] → Not confirmed by the sources above; the live floating IP tests in task 5.3 verify it.
- [Waiting for server deletion makes the acceptance suite slower] → Accepted; `make testacc` allows 120 minutes and `PARALLEL` can be raised.
- [An interrupted acceptance run leaves networks behind] → Test networks use a `test-` name prefix so they can be found and deleted. Routers the platform fails to remove do not carry a known name and use up quota, so the live run compares the project's routers before and after.
