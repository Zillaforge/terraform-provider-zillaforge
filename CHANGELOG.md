## 0.0.2-alpha

BUG FIXES:

- Handle external resource deletion drift consistently across `zillaforge_server`, `zillaforge_floating_ip`, `zillaforge_keypair`, and `zillaforge_security_group`:
  - Classify HTTP `404`, `409`, `401`/`403`, and transient server/network errors structurally via `*cloudsdk.SDKError` (`internal/vps/helper/errors.go`) instead of error-message substring matching.
  - Remove resources from Terraform state without error during `Read` on confirmed HTTP `404` (and terminal `DELETED` server status), retain `DELETING` servers in state without error, and preserve state while surfacing Error Diagnostics on `401`/`403`/`400`/`409`/`5xx`/network failures.
  - Treat confirmed HTTP `404` during `Delete` as idempotent completion across all four managed resources while preserving non-`404` errors (`400`/`409` dependency rejections, auth, and server errors). Keep `zillaforge_floating_ip` `Delete` calling `FloatingIPs().Delete` directly without auto-disassociation.
  - Harden inline floating IP disassociation (`DisassociateFloatingIPsForServer`) in `zillaforge_server` `Delete` and `Update` to verify ownership (`DeviceType == "server" && DeviceID == serverID`) via `Get` before calling `Disassociate`, skipping `404`, detached, or reassigned floating IPs without disturbing other servers.
  - Fix `WaitForServerDeleted` to complete strictly on confirmed HTTP `404`, fail immediately on non-transient errors (`401`/`403`/`400`/`409`/canceled/client request errors), and retry transient `429`/`5xx`/network/timeout errors until timeout.
  - Fix `zillaforge_server` NIC retrieval in `Read` (`404` removes state, non-`404` fails without wiping `network_attachment`), reject `wait_for_active = false` combined with `network_attachment.floating_ip_id` before server creation, and preserve created server ID and planned `network_attachment` during async `Create` (`wait_for_active = false`) when NICs are empty or NIC retrieval fails.

DOCUMENTATION:

- Align `zillaforge_server` schema descriptions (`keypair`, `password`, `user_data`), usage examples (`examples/resources/zillaforge_server/resource.tf`), and generated documentation (`docs/resources/server.md`) with the verified runtime wire contract (`keypair_id`, single-Base64 `password` and `boot_script`).

## 0.1.0 (Unreleased)

BREAKING CHANGES:

- Remove `primary` from `zillaforge_server` `network_attachment`. VPS has no primary NIC, so the value never had an effect. Delete the `primary` line from every `network_attachment` block, and any expression that reads it, but keep the existing block order. No server is changed or recreated, and existing state needs no manual edits.

FEATURES:

- Add `zillaforge_network` resource to manage ZillaForge VPS project networks. Supports creation (requiring tenant administrator permissions), in-place `name` and `description` updates, replacement on `cidr` or `gateway` changes, deletion, import by ID (rejecting the project's default network), IPv4 network CIDR / gateway-in-CIDR validation, and drift handling (`404`/`DELETED` removal, `DELETING`/`ERROR` retention).
- Add `zillaforge_images` data source to query VRM image tags (repository:tag). Supports filters: `repository`, `tag`, and `tag_pattern`. Includes acceptance tests and generated documentation.- Add `zillaforge_floating_ip` resource to manage floating IP addresses. Supports allocation, update (name/description), deletion, and import operations. Floating IPs are public IPv4 addresses from a shared pool.
- Add `zillaforge_floating_ips` data source to query existing floating IPs. Supports client-side filtering by `id`, `name`, `ip_address`, and `status` with AND logic. Returns a list of matching floating IPs sorted by ID.
- Add `zillaforge_volume` resource to manage VPS block storage volumes with create, read, in-place metadata update and size extension, delete waiting on confirmed HTTP `404`, import, configurable timeouts, and plan/apply protection against shrinking, type changes, and clearing descriptions.
- Add `zillaforge_volume_attachment` resource to attach and detach VPS volumes from servers with server-scoped operations, volume-scoped drift detection, never-observed attachment protection, replacement via detach-then-attach, import by `<server_id>/<volume_id>`, and configurable timeouts.
- Add `zillaforge_volumes` data source to list and filter VPS volumes by `id`, `name`, `status` (case-insensitive), and `type` with AND semantics, sorted by ID and including identifiable server attachments.

BUG FIXES:

- Fix a permanent plan diff on `zillaforge_server` when the network marked as `primary` did not have the lowest network ID.
