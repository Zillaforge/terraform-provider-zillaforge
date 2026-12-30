# Tasks

Write the tests in each task first and confirm that they fail before implementing.

## 1. Shared volume support

- [x] 1.1 Add volume, attachment, and data source models in `internal/vps/model/volume.go`, and SDK mapping in `internal/vps/helper/volume.go` (empty description to null, creation time to RFC3339), verified by helper unit tests
- [x] 1.2 Add the shared volume polling helper and the create, extend, delete, attach, and detach conditions from design decision 4, including the ordered pair classification shared by Read and Delete, verified by unit tests covering mixed-case error statuses, stale, exact, and oversized results for extend, every classification rule with and without the never-observed marker (including `available` plus an entry without a server ID, an entry without a server ID plus another server, recorded plus another server, `detaching` with nothing listed, and `detaching` with only another server), mismatched ID, `404`, transient retry, non-transient failure, cancellation, and timeout with last status
- [x] 1.3 Add plan modifiers that reject a volume type change, a smaller size, and a cleared description, with checks reusable from update, plus a positive-duration validator, verified by unit tests including null prior state, unknown values, and a type diagnostic that names `terraform taint` and data loss
- [x] 1.4 Extend `mockVPSAPI` with volume CRUD, extend, and server volume attach/detach, with controllable delays for status, size, and attachment visibility, and a snapshot delete rejection, verified by `go test ./internal/vps/resource/` with existing tests still passing

## 2. Volume resource

- [x] 2.1 Implement `zillaforge_volume` schema, create, read, and import, and register it in the provider, verified by loopback tests for create, zero-diff plan, invalid values including sizes 0, 2147483648, and 4294967297 and empty strings, both literal and resolved during apply with no mutation sent, wait failure leaving a tainted instance that destroy removes, `404`/`DELETED`/`DELETING`/`ERROR` refresh, non-`404` errors preserving state, and valid and missing import
- [x] 2.2 Implement update, verified by loopback tests for metadata-only requests, extension with delayed size, size above target, rejected in-use extension keeping the attachment, partial failure state, timeout-only change with no mutation, plan rejection of shrink, type change, and cleared description, and rejections for values unknown at plan time (including an empty `description` where none was set) combined with a rename and sending no mutation
- [x] 2.3 Implement delete, verified by loopback tests for waiting until `404`, already-missing volume, an attached volume producing an error with no DELETE or detach request, and a snapshot `409` that preserves state with no snapshot request
- [x] 2.4 Verify explicit replacement with a loopback test: `terraform taint` plus a changed `type` replaces the volume, detaching a referencing attachment first (complete after 3.2)
- [x] 2.5 Add acceptance tests using `RequireVolumeTypes()` for create, update, extend, import, and delete, verified by `make testacc TESTARGS='-run=^TestAccVolumeResource_'` in a configured environment
  - Verified 2026-12-30 live: `make testacc TESTARGS='-run=^TestAccVolumeResource_'` PASS (TestAccVolumeResource_CRUDExtendImport 26.53s) with `pegasus-cloud-kong:8000` and project `97b97d59-0276-4681-9bf9-5f5e716af86b`.
- [x] 2.6 Add schema descriptions, `examples/resources/zillaforge_volume/{resource.tf,import.sh}`, and generated docs covering unsupported changes, the taint procedure and data loss, in-use extension, snapshot-schedule removal, the scope of HTTP `404`, and backend retention when VRM snapshots exist, verified by `make generate` producing no further diff on a second run

## 3. Volume attachment resource

- [x] 3.1 Implement `zillaforge_volume_attachment` schema, create, read, and import, and register it in the provider, verified by loopback tests for attach, multiple volumes, rejected attach without state, wait failure leaving a tainted instance with the unobserved marker, refresh keeping a never-observed absent pair and clearing the marker once seen, detached/moved/deleted drift, undetermined pairs staying in state, transitional status, errors preserving state, and valid, malformed, unattached, and system-disk (`404` volume) import
- [x] 3.2 Implement timeout-only update and delete, verified by loopback tests for detach, moving between servers in detach-then-attach order, combined destroy order, missing server or volume, a volume moved to another server remaining attached there while the original server is unavailable, detach `404` while the pair is still listed, a failed follow-up lookup preserving state, rejected detach preserving state, a timed-out detach followed by a second destroy that delays volume and server DELETE until the pair is detached, and for never-observed attachments: appearance after more than 30 simulated seconds of `available` then detach, completion when attached elsewhere or in error, and `available` until timeout preserving state with a diagnostic that contains both administrator verification conditions and the retry advice; an entry without a server ID that later identifies the recorded server and is then detached; and for an observed pair that disappears: destroy completing without manual action
- [x] 3.3 Add acceptance tests with flavor, image, network, and volume type prerequisites for attach, move, detach, import, and destroy, plus a separate extend-while-attached test that skips unless `TF_ACC_VOLUME_EXTEND_IN_USE=1` (documented in `README.md`), recording whether that test ran or was skipped, verified by `make testacc TESTARGS='-run=^TestAccVolumeAttachmentResource_'` in a configured environment
  - Verified 2026-12-30 live: `make testacc TESTARGS='-run=^TestAccVolumeAttachmentResource_'` PASS (TestAccVolumeAttachmentResource_AttachMoveDetachImport 79.36s, TestAccVolumeAttachmentResource_ExtendInUse SKIP — `TF_ACC_VOLUME_EXTEND_IN_USE!=1: skipping`, documented in README.md; with `TF_ACC_VOLUME_EXTEND_IN_USE=1` the backend returns `error_extending` as expected for this environment, correctly rejected).
- [x] 3.4 Add schema descriptions, `examples/resources/zillaforge_volume_attachment/{resource.tf,import.sh}`, and generated docs covering first-boot availability, the `create_before_destroy` limitation, and the verification required before removing an undetermined attachment from state, verified by `make generate` producing no further diff on a second run

## 4. Volumes data source

- [x] 4.1 Implement and register `zillaforge_volumes`, verified by unit tests for each filter, AND semantics, status case, ordering, null description, empty results, and omitted unidentified attachments, and by loopback tests for a successful read and a platform error
- [x] 4.2 Add acceptance tests for listing and filtering a self-created volume, verified by `make testacc TESTARGS='-run=^TestAccVolumesDataSource_'` in a configured environment
  - Verified 2026-12-30 live: `make testacc TESTARGS='-run=^TestAccVolumesDataSource_'` PASS (TestAccVolumesDataSource_ListAndFilter 17.21s).
- [x] 4.3 Add schema descriptions, `examples/data-sources/zillaforge_volumes/data-source.tf`, and generated docs covering credential visibility, verified by `make generate` producing no further diff on a second run

## 5. Integration

- [x] 5.1 Add the three features to `CHANGELOG.md` and verify that `make lint`, `env -u TF_ACC go test -race -count=1 ./...`, and `openspec validate add-volume-resources --strict` pass
- [x] 5.2 Add a combined acceptance test in which the data source filters by volume ID and has `depends_on` the attachment; after one apply assert the volume ID, server ID, and server name in its attachments, then a zero-diff plan and a successful VPS `GET` of both IDs, and after destroy that `GET` with the same credentials and project returns `404` for both, verified by `make testacc TESTARGS='-run=^TestAccVolumeStack_'` in a configured environment
  - Verified 2026-12-30 live: `make testacc TESTARGS='-run=^TestAccVolumeStack_'` PASS (TestAccVolumeStack_FullLifecycle 74.40s).
