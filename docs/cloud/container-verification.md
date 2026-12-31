# Cloud container verification

The case IDs follow the container acceptance plan. Each row separates the
expected behavior from the observations. The last column identifies gaps in
this run. See the [operations guide](containers.md) for configuration.

## Environment

- The host ran macOS arm64 with Go 1.27.5. Podkit passed its Go suite and
  vet. The final race checks covered the root, OCI, Linux, memory and VFS
  packages. Podkit paths below refer to its separate source tree.
- Clara tests used temporary SQLite databases, local blobs and Linux arm64
  root tar fixtures. Selected database tests also ran on PostgreSQL 19.
  Payment tests used the debug provider. Time boundaries used controlled
  timestamps.
- Browser checks used local Cloud in demo mode, Vite, Chromium, a built-in
  node and a second local process connected back to Cloud. The guest was
  Linux arm64 Alpine 3.21. Screenshots were inspected at 1440 × 900 for an
  administrator and 390 × 844 for a separate member session.

## A. Podkit resources and storage

Evidence includes Podkit's `managed_test.go`, `internal/linux/usage_test.go`,
`internal/vfs/root_quota_test.go`, `internal/vfs/demand_test.go` and
`oci/files_test.go`, plus the [Cloud lifecycle tests](../../modules/containers/cloud/integration_test.go).
The large A1 and A2 measurements used a temporary Go test overlay in
Podkit's Linux kernel package. Separate tasks wrote every byte in their
address spaces under the kernel's locking rules. These measurements
exclude guest shells and external programs. The retained cases in
`internal/linux/usage_large_test.go` also passed with the race detector.
Reproduce them from the Podkit root with the following command.

```sh
go test -tags=podkit_large -count=1 -v -run '^TestLargeResident' ./internal/linux
```

| Case | Input and expectation | Observed | Unverified |
| --- | --- | --- | --- |
| A1 | Charge shared pages once, then charge private copies and memory files. | In 0.30 s, parent writes, fork, 20 MiB of child changes and a 200 MiB `/dev/shm` file took usage through 0 → 100 → 100 → 120 → 320 MiB. Two shared mappings per task and unlink kept it at 320. Task exits reduced it to 300 then 0. Two SysV mappings separately charged 8 KiB once. | Equivalent accounting across tmpfs and memfd at this scale. |
| A2 | Enforce a 1 GiB aggregate cap on two concurrent 700 MiB private mappings and recover capacity. | In 0.43 s, each task wrote 512 MiB, totaling 1,073,741,824 bytes. The next page returned `ErrMemoryLimit` and only its requester exited. The survivor reached 700 MiB. Usage returned to zero, reached 1,024 MiB on reuse and returned to zero again. | Distinguishing exit 137 across memory exhaustion, manual stop and cancellation in real commands. |
| A3 | Read before first start, after stop and during retention without starting or modifying the guest. | `TestFileView` preserved disk signatures and blocked startup, rename and deletion while open. Cloud read before boot without a run ID, read after manual stop and copied retained data out. | Every access type in each state, first volume initialization and Cloud operations racing a live stream. |
| A4 | Isolate a 20 GiB layer from a 5 GiB volume. Reduce the layer below usage and allow cleanup. | `TestRootQuotaOverLimitReplace` reduced two pages to one, blocked growth, preserved data and recovered space after truncation. `TestManagedVolumeRoundTrip` rejected a fourth byte on a full three-byte volume. | Full-size limits, simultaneous saturation and volume expansion while the layer is full. |
| A5 | Read a small file without loading unrelated data. Measure a 3 GiB layer in a 1 GiB guest. | Measurements below. Tests covered sparse holes, truncation, corrupt extents and snapshots of unloaded data. Listing needed no payload extents and reading the probe needed one. | Physical block I/O and repeated timing distributions. |

### A5 measurements

Podkit's `tools/perf/disk/README.md` records the commands and results for
empty, 256 MiB and 3 GiB payloads. Each operation ran once in a fresh
process on a 48 GiB host with filesystem caches retained. The guest had
one virtual CPU. The 3 GiB payload occupied 384 dense extents alongside
a two-byte probe. Extent counts exclude the extra verification pass.

| Operation | Eager baseline, ms / peak RSS MiB | Current, ms / peak RSS MiB | Logical extents, before → after |
| --- | ---: | ---: | ---: |
| List root | 2108.85 / 2210.42 | 13.54 / 33.53 | 385 → 0 |
| Read probe | 1729.63 / 3189.41 | 13.07 / 33.34 | 385 → 1 |
| Stream and hash | 2934.80 / 3188.59 | 2812.69 / 78.69 | 385 → 384 |
| Open VM and run probe command | 1516.17 / 3190.06 | 17.24 / 36.42 | 385 → 1 |
| Rewrite one byte, close and reread | 4269.89 / 6012.66 | 56.75 / 120.19 | 385 + 1 → 1 + 1 |

The full stream returned its first byte in 16.58 ms and sustained
1,092 MiB/s including SHA-256. The rewrite peak includes a second pass
that verified all other bytes.

## B. Provisioning and admission

See the [upgrade](../../internal/store/cloud/container_state_test.go),
[reconciliation](../../modules/containers/cloud/control/service_test.go),
[scheduling](../../modules/containers/cloud/control/ledger/schedule_test.go),
[billing](../../modules/billing/cloud/containers_test.go) and
[wake cancellation](../../modules/containers/cloud/workspace_test.go) tests.

| Case | Input and expectation | Observed | Unverified |
| --- | --- | --- | --- |
| B1 | Start fresh and upgrade with zero allocations, then enable the default tier for existing and new accounts. | Both databases initialized with zero instances, orders or holds. A second fixture converted overlapping memberships to ordered nodes, preserved bindings, jobs and reservations, and left empty selections unassigned on two consecutive starts. SQLite reconciled 257 accounts and one new account. Reopening the service left the revision unchanged. | PostgreSQL multi-page provisioning and upgrades from production snapshots. |
| B2 | Select the same node across tiers without double booking. Respect balanced, ordered and pinned placement. | Scheduler tests selected the roomier node, honored node order and fallback, and kept a pinned instance waiting. Two buyers raced for the same slot on both databases. One won. | Concurrent placement across multiple physical hosts. |
| B3 | Deliver two of three default slots immediately and fill the third once. Keep manual grants independent. | One of two default slots waited and later reused its ID. A three-slot renewal preserved the count. Two subscription slots coexisted with permanent and timed manual grants. | Exact three-slot scenario with two available slots and simultaneous use of other tier benefits. |
| B4 | Strict admission should hold all required capacity once, keep uncertain payments reserved and release canceled orders. | `TestContainerAdmission` covered quotes, duplicate orders, contention, processing, cancellation and renewal on both databases. Strict grants and redemption rolled back when short one slot. Automatic fallback queued. | Contention for every activation method and live provider reconciliation. |
| B5 | Lose a reservation before settlement. Rebook once or refund once and preserve the old term. | SQLite debug payments switched to a replacement node or produced one full refund with the original tier and end time intact. Repeated success after delivery and node loss caused no refund. | Delayed callbacks and refund settlement through an external payment provider. |
| B6 | Share one wake across a Shell request and write. Cancel one or both before dispatch. | A recording worker counted one start and one write after Shell cancellation. Canceling both released capacity with zero dispatches. Explicit start survived cancellation. | Cancellation concurrent with reconnect recovery or subscription backfill. |
| B7 | Release idle compute, preserve disk and wait at the original node unless migration is allowed. | Scheduler tests covered reserved compute, queued wake, pinned placement and target reservations including the volume. Source disk stayed charged through cleanup. | Losing the source during an automatic wake migration. |

## C. Runtime and grant lifecycle

The [worker tests](../../modules/containers/cloud/node/worker_test.go) and
[terminal tests](../../modules/containers/cloud/node/process_test.go) use real
Podkit instances, simulated terminal writers and controlled clocks. The
fixtures in section B cover policy transitions separately.

| Case | Input and expectation | Observed | Unverified |
| --- | --- | --- | --- |
| C1 | Start once under concurrent demand and apply the selected command and exit policies. | The default root tar started without an entry command. Podkit `TestManagedTasks` terminated the remaining child after exit 7 and kept a second shell usable on both guest architectures. B6 counted one wake. [Guest restart tests](../../modules/containers/cloud/node/guest_test.go) ran a custom command on Alpine 3.24.4 arm64 and amd64. Command restart preserved the PTY and run ID. Guest restart replaced both. Neither left a sleeping child. | Image default command, startup failure and independent background output with keep-running. |
| C2 | Back off to 60 seconds, honor retry limits and resume output by cursor. | `TestRetryDelayAndLimit` checked 1, 2, 4, 8, 16, 32, 60, 60, 60 seconds and exhaustion after two retries. After disconnection and a manual stop both guests returned two complete 70,000-byte lines, tail markers and exit 7 records by cursor. Cold migration preserved startup log bytes. | Unlimited retries over long intervals, cursor gaps and forced shutdown during output. |
| C3 | Stop 30 minutes after the last managed activity. | A busy transfer or connected terminal prevented shutdown. Background polling left the terminal lease unchanged. The guest ran at 29 minutes 59 seconds and stopped at 30 minutes with reason `idle`. | The full timed sequence with silent Shell, background services and continuous operation. |
| C4 | Enforce expiry during disconnection and preserve manual stops on reconnect. | A five-minute grant expired during a 15-minute grace period. Blocked terminal input also allowed expiry. Immediate disconnect followed by recovery respected manual stop and rejected an older revision. All nine disconnect and recovery combinations passed for on-demand, continuous and manually stopped guests. | Restarting the service during grace. |
| C5 | Reduce three slots to one by priority then age. Restore retained IDs within seven days. | Three delivered slots were reduced to one. Equal priorities kept the oldest. A higher priority kept the newest. Upgrading one millisecond before the seven-day deadline restored the three original IDs. Other tests checked the exact expiry and extension. Manual and permanent grants stayed independent. Browser redemption restored the original ID. | A full seven-day wall-clock wait. |
| C6 | Prevent stale cleanup from deleting renewed data or a reassigned volume. | An offline node and a pending payment each delayed deletion. Cancellation unblocked it. Reopening allocated a fresh ID once deletion began. Deleting a container detached its retained volume. | Racing renewal against claim, dispatch and acknowledgment, including default and rebound volumes. |
| C7 | Defer upgrades, apply reductions promptly and combine migration with resize in one restart. | `TestResizeAndNodeChange` deferred CPU growth, selected immediate action for mixed changes, waited for the target and preserved manual stop. | Every timing override, running state and node-change mode, plus the combined restart count. |

## D. Access and transfers

See [RPC and HTTP permissions](../../internal/server/containers_test.go),
[Agent catalogs](../../modules/chat/cloud/workspace/workspace_prompt_test.go),
[workspace integration](../../modules/containers/cloud/integration_test.go) and
[transfer fault tests](../../pkg/tool/fs/transfer_test.go).

| Case | Input and expectation | Observed | Unverified |
| --- | --- | --- | --- |
| D1 | Restrict owner actions and record the administrator performing privileged operations. | RPC rejected six administrative actions from the owner and hid the workspace from another user. HTTP transfers enforced ownership. File and terminal-close audit entries recorded the administrator. A copy used the owner's storage. | Every owner action and cross-account Agent calls through all tool paths. |
| D2 | Avoid waking on reads. Require explicit start after manual stop and allow only reads or copies out during retention. | Offline downloads stayed stopped. Upload woke an eligible guest. Stopped writes and moves failed. Retained copies succeeded and a rejected move left the destination absent. | Both move directions and every Shell, terminal, subagent and Code Mode path in each state. |
| D3 | Keep the Shell catalog stable and route workspace paths without enabling Cloud local commands. | Parent and subagent tool catalogs stayed stable across device changes. Cloud local Shell failed. The member selected a container, ran `echo` and followed a chat reference. | Combined SSH and node outages, directory changes, delayed terminal closure and Clara Code routing regression checks. |
| D4 | Copy and move between endpoints. Reject collisions by default and replace the entire target on request. | Cloud and container transfers replaced files and nonempty directories across types. Moves crossed a volume boundary. Browser copies rejected collisions then replaced on request. A cross-node move passed `cmp`. Simulated publication loss preserved the source. | Live device and SSH pairs and crash recovery on each endpoint. |
| D5 | Preserve concurrent edits and remove temporary files after confirmed success. | Host transfer tests covered same-name replacement, late children and open writers. Worker checks blocked changed content. Podkit blocked writable shared mappings and hard-link writers. A successful reverse-node move left no `.clara-` entries. | End-to-end disconnection followed by successful confirmation of a file move. |

## E. Images and recovery

See [reimage and restore](../../modules/containers/cloud/integration_test.go),
[migration fault injection](../../modules/containers/cloud/recovery_test.go)
and [image accounting](../../modules/containers/cloud/control/ledger/schedule_test.go).

| Case | Input and expectation | Observed | Unverified |
| --- | --- | --- | --- |
| E1 | Resolve global, tier and manual images for new instances. Keep existing versions and avoid duplicate cache charges. | Browser checks pulled Alpine, set the default and distributed it. Tests loaded a tar, resolved the global, tier and explicit images, preserved all existing images after changing the default and counted overlapping reservations once. | Image-only export and both distribution scopes with a cache miss. |
| E2 | Back up before reimaging. Keep the ID and volumes while replacing the layer. | The new layer contained the second image and omitted the old work file. The volume stayed readable. Importing the backup recovered the original layer and volume. The browser showed a seven-day backup. A failed disk flush prevented archive publication. | Rebuild failure injection and verification of restoration before switching. |
| E3 | Restore a complete export offline to fresh IDs with links, ownership and mounts intact. | Browser export, download, upload and restore succeeded. A test restored a distinct container ID. Podkit preserved hard links, a symlink and UID/GID 1234/4321 and rejected a truncated volume. | Empty-cache disconnected import, cross-account restore, unique volume IDs and expiry overrides at 24 hours and seven days. |
| E4 | Interrupt cold migration and resume or roll back without duplicate ownership or data loss. | Two real workers with wrapped clients resumed export and receive at byte 317 after restarts. Lost restore and purge replies caused one binding change, no reinstall and no stale source start. Expiry before switching preserved the original read-only binding while the target was offline. Reconnection removed the target layer, volume, transfer and archive once. An 8.1 MB browser migration kept the original ID. | Two reverse connections under fault injection, reservation and verification failures, and incompatible target filesystems. |
| E5 | Isolate artifacts from member quotas and keep control traffic available during resumable transfers. | Local blobs supported backup and migration recovery. A reverse node round-tripped 1,400,000 bytes. E4 checked offset recovery. | Disabled or full libraries, account removal, library collection, S3, transfer cancellation and simultaneous heartbeat and terminal traffic above the RPC limit. |

## F. Interfaces, networking and delivery

| Case | Input and expectation | Observed | Unverified |
| --- | --- | --- | --- |
| F1 | Administer nodes, resources, images, volumes, grants, migration and recovery. Inspect subscription terms and audit. | Desktop browser checks registered a node, distributed an image, assigned a workspace, mounted a volume, managed files, stopped and started a guest, granted a subscription, migrated, exported, restored and reimaged. Desktop and narrow-screen checks also covered node ordering and a saved change to balanced placement. D1 checked stored audit identities. | Capacity and disconnect controls, failure and freshness displays, all billing views and zero-quota presentation. |
| F2 | Operate a member workspace and inspect expiry and unavailable actions at desktop and narrow widths. | The narrow member session ran `id` in a terminal, selected a chat target, saw seven days remaining and a download/copy-only menu after termination, copied out and redeemed access. | Member desktop and narrow admin views, complete logs and usage, member rename, priority and lifecycle actions. |
| F3 | Check direct guest egress and its override while preserving management access. Expose no application forwarding. | A manual policy with guest networking disabled supported file operations and migration over the reverse connection. Both offline guest architectures accepted Shell commands and PTY input. | Direct network probes for both grant types and checks for HTTP preview or TCP/UDP forwarding. |
| F4 | Ship Cloud and the independent node as separate `linux/amd64` Docker images. Publish six platform archives for Clara Code only. | Both image contexts contained their Dockerfile and one statically linked x86-64 Linux executable. BuildKit parsed both Dockerfiles. A Linux amd64 Podkit guest ran the node entrypoint with `--version`. Mock registry tests covered both services on GHCR and Forgejo, version and latest tags, stale revisions, cache fallback and invalid platforms or node versions. The Code manifest contained only its six archives. | The host had no Docker daemon. Actual image builds, runtime checks in Docker and registry publication remain unverified. |

The [release procedure](../../scripts/release/README.md) resolves the
[Podkit module](https://github.com/ClarkQAQ/podkit) from [go.mod](../../go.mod)
and [go.sum](../../go.sum). Inspect a binary with `go version -m` to verify the
module version and checksum. The Linux amd64 and arm64 guest checks in C1
ran on the macOS host.

To repeat the guest restart tests in Clara, point `PODKIT_TEST_ROOTFS` at
the arm64 Alpine minirootfs tar.gz and `PODKIT_TEST_ROOTFS_AMD64` at the
amd64 archive. Run `go test -race -run '^TestGuestRestart$' ./modules/containers/cloud/node`.
Each unset fixture skips its corresponding architecture.
