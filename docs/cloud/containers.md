# Podkit workspaces in Clara Cloud

Cloud owns the account bindings and schedules Linux workspaces on its built-in node and on independent nodes. An independent node opens an outbound connection to Cloud. It needs local persistent storage and does not need an inbound port. Clara Code keeps using its local workspace.

## First deployment

1. Start [Clara Cloud](README.md). Open Administration → Containers → Nodes and select the built-in node. Set its scheduling capacity to match the host. Its initial capacity is the host CPU count, 4096 MiB of guest memory and 102400 MiB of disk. These are scheduling budgets. Allow additional host memory for runtime overhead and the writable data in use. Podkit loads dense file extents on demand. Snapshots and some sparse or resizing operations can still load whole files.
2. Pull an image by registry reference or upload a Linux root tar, Docker save archive or OCI archive. Choose the Linux guest architecture. Set the global default image and distribute the version to the selected node. Cloud also sends missing versions on demand. A workspace retains its image digest across restarts and migrations.
3. Assign a manual workspace to a test account. Select a node, enter the per-instance limits and select an expiry or permanent access. Verify a file download, a terminal and an export before enabling subscription capacity.
4. In the subscription editor, set the count and limits per instance and select the eligible nodes for each tier. Every tier starts at zero, including the fallback tier. Enabling a nonzero fallback can provision every account without an active paid tier. Check available disk first.

## Connect an independent node

Register the node in Administration → Containers and save the returned ID and token. The independent node is published as a `linux/amd64` Docker image. Use one persistent volume per node and reuse it when replacing the container. The node connects to Cloud without a published port.

```sh
export CLARA_CLOUD_URL=https://cloud.example.com
export CLARA_NODE_ID=your-node-id
export CLARA_NODE_TOKEN=your-registration-token
docker run -d --name clara-node --restart unless-stopped --platform linux/amd64 \
  -e CLARA_CLOUD_URL -e CLARA_NODE_ID -e CLARA_NODE_TOKEN \
  -v clara-node-data:/data ghcr.io/clarkqaq/clara-container:latest
```

For Forgejo use `forgejo.gulugulu.moe/gulugulu/clara-container:latest`. To match a specific Cloud release, use its version tag in place of `latest`.

The command also accepts `--url`, `--id` and `--token`. The reverse proxy must forward WebSocket upgrades on `/api/containers/connect`. Protocol version 1 uses independent HTTP/2 streams over the connection for operations, logs, terminal I/O and data. Every 15 seconds Cloud checks for an idle link and sends a WebSocket ping only when no stream is active. The reply uses the current HTTP request timeout from **System → Processing limits**. Starting a stream while a ping is pending prevents that probe from retiring the connection. The worker answers automatically. Both ends leave HTTP/2 idle probes disabled so an older connection cannot enforce an earlier ping timeout. A disconnected worker retries every 2 seconds. Guest networking defaults to direct outbound access. Turning it off leaves the control connection usable. There is no guest application port forwarding.

File, image and artifact uploads use the [upload idle timeout](limits.md#uploads-and-attachments). Independent downloads use the HTTP interval. New bytes advance only the current transfer. An upload stops counting idle time at the end of its input, before receiver-side checks and commit. A stalled HTTP/2 stream can end while other streams continue. Tool transfers share the remaining execution deadline, even when the operation lasts longer than the HTTP timeout. Losing the whole connection interrupts all outstanding streams. Reconnect restores the link without replaying the caller's file change or command.

The [node protocol](../../modules/containers/cloud/node/protocol.go) sends a newline-terminated JSON header and an optional binary body on each [reverse HTTP/2 stream](../../pkg/util/httputil/reverse.go). [The stream decoder](../../pkg/util/jsonstream) preserves any body bytes read with the header. Node authentication, reconnects and operation status stay in the container service and worker.

For development, run `go run ./cmd/clara-container --data /path/to/node` from the Clara root with the connection variables set. Go downloads [Podkit](https://github.com/ClarkQAQ/podkit) at the version in [go.mod](../../go.mod). [Release builds](../../scripts/release/README.md) use the same version and checksums.

## Allocation and billing

* In Administration → Containers, select an owner's display name to inspect the account. The administrative `list` response includes one account reference per distinct owner. Cloud looks up every owner in batches of 500 IDs to stay within SQLite's query parameter budget. A deleted account keeps its ID and displays a localized placeholder. Personal container lists omit the account references.
* Manual assignments and archive imports specify one node (`policy.nodeId`). Use cold migration to change an existing binding. Image distribution targets one `nodeId` per request. Subscription tiers specify an ordered list of distinct nodes (`nodeIds`). Balanced placement compares remaining CPU, memory and disk. Priority placement tries the selected nodes in order. Capacity is shared across tiers that select the same node. Adding a node does not change any tier.
* The effective tier defines the number of subscription workspaces. Each receives the same limits. Grant reconciliation provisions available slots first, queues the rest and fills them as capacity becomes available. Manual grants are independent.
* Strict admission reserves capacity for an active purchase, redemption, upgrade or manual activation. A quote reserves nothing. Cancellation or confirmed nonpayment releases the reservation. Pending payment confirmation keeps the reservation. If settlement cannot reacquire capacity, the previous tier remains in place and the payment enters the refund flow. Automatic fallback always queues and leaves the other benefits available.
* Users can set retention priority. Higher priority wins, then earlier creation time. Excess or expired grants stop running. The retention window is seven days by default. Renewing within the window restores the original instances. An expired manual grant can be extended individually. Expired data is collected after the window and reconciliation with an online node. Pending subscription payments delay collection.
* Resource changes apply immediately, when idle or on next start. Upgrades default to next start and downgrades to immediate. Mixed changes default to the earlier policy. Removing the current node from a tier normally preserves existing bindings (`nodeChange: keep`). The other choices require migration before the next start or immediately. Migration and resizing share one stop.
* CPU and memory are released at idle stop unless reserved. Writable disk, cached images and volumes remain accounted for. An idle instance waits for capacity on its original node unless automatic cold migration is enabled. A missing source node leaves the workspace waiting.

### Upgrading existing placements

On the first server start after upgrading, Cloud converts the previous pool memberships to explicit node IDs in the control state and billing catalog in one transaction. It keeps the original priority order, sorts nodes within each group by ID and keeps the first occurrence of each node. Bound manual workspaces stay on their current node. Unassigned manual workspaces retain their candidates until first placement. Empty selections remain queued until an administrator chooses a node. Existing reservations, migration jobs, disks and purchase terms are preserved.

The billing section of an administration backup includes tier settings. Node registrations and images stay with the source deployment. Before moving a catalog to another deployment, check that its node and image IDs exist there. For backups from a release using pools, upgrade and re-export the source catalog first. A workspace archive can be restored directly to a selected node.

## Access and execution

Open **Settings → Devices → Containers** to view your workspaces. Select a container name to check its status, workspace address, assigned resources and usage.

Select a workspace in chat or use the stable URL in Code Mode. Use a complete target path when copying or moving.

```js
await tools.shell({cwd: "container://ID/work", command: "ls -l result.txt"})
return await tools.clara__transfer__copy({from: "container://ID/work/result.txt", to: "local:///mnt/result.txt"})
```

A container can exchange files with Cloud storage, a connected device, SSH or another container. A name collision fails by default. Explicit overwrite replaces the whole destination, including destination-only children. The source of a move must be writable. The node checks the copied metadata, directory members, content and outstanding writers while the guest is paused. On conflict, review the published destination and the preserved source before retrying. Cloud local paths support only file operations.

| State | Browse, read, download and copy out | Write, move, Shell and terminal |
| --- | --- | --- |
| Running | Available | Available |
| On demand or idle stop | Offline | Starts on demand |
| Manual stop | Offline | Requires explicit start |
| Retained after expiry | Offline | Requires restored entitlement |
| Unreachable node | Wait for reconnection | Wait for reconnection |

Owners can rename, set priority, view usage and logs, start, stop and restart. Administrators control provisioning, quotas, placement, migration, images, volumes and deletion. The built-in Shell and terminal use `/bin/sh` inside the image. The image must supply it to use those two operations.

The normal workspace starts without running the image command. A policy can enable the image command or run a custom script. Keep-running records exit status and logs. Stop-on-exit stops the workspace. Restart-on-failure restarts the command tree or the whole workspace. Consecutive retries wait 1, 2, 4, 8, 16, 32 and then 60 seconds. A zero retry count means unlimited. A positive count pauses retries at exhaustion. Logs and terminal reads use byte cursors with 64 KiB per read. Reading more output never executes a command again.

An active terminal view renews a 90-second connection lease on the node. This allows for missed browser polls. An explicit detach releases the lease immediately. If a browser vanishes, idle time starts at lease expiry. Status checks and terminal listings do not renew it. The PTY can remain available until the container stops.

The default idle interval is 30 minutes from the end of the last active command, managed operation, transfer or terminal connection. An independent background service alone does not prevent idle stop. Configure continuous operation for persistent services. Disconnected nodes can continue, stop immediately or stop after a grace period. The last known authorization deadline always applies. Reconnection can use the running policy, the previous state or explicit start. A manual stop remains in force.

## Storage, recovery and rollback

Cloud stores grants, desired and observed states, reservations, binding versions and jobs in a single revisioned ContainerState record. PostgreSQL serializes changes with a row lock and SQLite uses immediate write transactions. Run a single active Cloud scheduler for a database. The scheduler collects usage on its two-second cycle and merges samples on the next pass. Changes to execution, authorization or binding invalidate stale samples. Images and archives use the configured local or S3 blob backend in a separate namespace. They do not use a member's library quota. The built-in node lives under `DATA_ROOT/containers/builtin`. External nodes keep their own working data.

The writable layer and each optional data volume have separate disk limits in MiB. Guest resident pages, memory files and shared mappings share the memory allowance. A reduced disk limit leaves existing data readable. Remove data to make room for new writes. Administrators create, expand, mount, unmount and delete volumes. Stop the previous owner or finish unmounting before moving a volume. Retained volumes become detached when their container is deleted.

* A cold migration stops the source, exports the layer, image and volumes, verifies the archive on the target and changes the binding transactionally. The source disk remains reserved during cleanup. If authorization ends before the switch, the source stays bound and read-only during retention. On reconnection the receiver removes only the unpublished copy marked by that job. A retry resumes at the receiver's stored offset. Check the job phase and node status before intervening. Never start a second copy by manually copying a live node directory.
* A complete export contains the image, writable layer, startup logs, optional volumes and configuration. Choose a destination node on import. Import creates a new manual grant and fresh container and volume IDs. The original account and lifetime are not restored. Reimaging creates a full backup, keeps the ID and volumes and starts with a fresh writable layer. Import the backup to recover old files.
* Export retention defaults to 24 hours and replacement backups to seven days. Administrators can change both. Zero disables timed expiry for these artifacts. This differs from a zero-day grant retention period, which allows cleanup as soon as the grant ends.
* Back up the database, blob storage, Cloud data directory and external node directories together with writes stopped. The account library export alone does not include node disks. Before rollback, pause new allocations and finish or reconcile outstanding transfers. Keep authorized expiry handling active. Restore compatible versions of the control database, node data and SDK together.

See the [verification record](container-verification.md) for the tested platforms, failure cases, performance measurements and remaining coverage.
