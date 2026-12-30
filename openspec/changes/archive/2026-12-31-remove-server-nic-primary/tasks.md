# Tasks

## 1. Remove `primary` from the provider

- [x] 1.1 Remove `primary` from the `network_attachment` schema, `NetworkAttachmentModel`, `NetworkAttachmentAttrTypes`, and every state mapping in `internal/vps/helper/server.go` and `internal/vps/resource/server_resource.go`; delete `hasExplicitPrimaryAttachment`, `resolveAttachmentPrimary`, `internal/validators/network_attachment_validator.go`, and comments describing a primary flag; verify with `go build ./...` and that `grep -rnE 'tfsdk:"primary"|"primary":|NetworkAttachmentPrimaryConstraint|resolveAttachmentPrimary' internal --include=*.go --exclude=*_test.go` finds nothing
- [x] 1.2 Update the `network_attachment` schema description with the statements required by the spec (creation order, guest routing, no reordering) and the import order note from the design; verify by reviewing the generated text in task 2.2
- [x] 1.3 Remove `primary` from server unit, protocol, loopback (server, network, volume attachment), and acceptance fixtures and assertions; delete `TestResolveAttachmentPrimary`; keep all other assertions; verify with `go vet ./...` and `go test ./internal/...`
- [x] 1.4 Add a loopback test where the first attachment has the higher network ID: the create request lists NICs in block order, state keeps that order, and the next plan is empty; verify the test passes
- [x] 1.5 Add a loopback test that puts `primary` into both attachments of the stored state file and then plans with a configuration without `primary`, expecting an empty plan; verify the test passes
- [x] 1.6 Add a loopback test that a configuration setting `primary` fails validation with an unsupported argument error naming `primary` and sends no request to the mock API; verify the test passes

## 2. Documentation

- [x] 2.1 Remove `primary` from `examples/resources/zillaforge_server/resource.tf` and `examples/resources/zillaforge_network/resource.tf`, and explain block order in the multiple-network example; verify with `terraform fmt -check -recursive examples`
- [x] 2.2 Run `make generate` and verify `docs/resources/server.md` and `docs/resources/network.md` no longer mention a `primary` argument and `server.md` contains the new statements, with no unrelated generated changes
- [x] 2.3 Add a breaking change entry (delete the `primary` line, keep the block order, no server is changed) and a bug fix entry (false diff when the primary network did not have the lowest ID) to the unreleased section of `CHANGELOG.md`; verify both entries are present

## 3. Integration checks

- [x] 3.1 Run `gofmt -l` on changed Go files, `golangci-lint run`, `go vet ./...`, and `go test ./...`; verify there are no new findings or failures
- [x] 3.2 Run `make testacc TESTARGS='-run=^TestAccServerResource_MultiNetwork$$'` against a real project five times, since network IDs are random; verify each run's output contains `--- PASS: TestAccServerResource_MultiNetwork` (a `SKIP` or a missing line means this task is not done)
