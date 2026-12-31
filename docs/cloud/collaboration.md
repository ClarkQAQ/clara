# Build a collaborative editor

For sharing links and editing in the browser, see [Sharing and document collaboration](usage.md#sharing-and-document-collaboration). To implement a client, use [PagesService](../../modules/knowledge/proto/cloud/v1/pages.proto) over [authenticated Connect](api.md) for Markdown or [conditional file writes](#other-formats) for other formats.

## Identify the document

Pass a writable folder's `parentId` or `root` to `CreatePage`. The default kind is `page`. Keep the stable ID through moves and renames. Copies receive new IDs.

| `kind` | Stored document | `pageId` |
| --- | --- | --- |
| `page` | `<title>.md` with `type: page` | File ID |
| `memory` | `<title>.md` with `type: memory` | File ID |
| `skill` | `<title>/SKILL.md` | Skill directory ID |

A manifest can also omit its type when it has a title or name. Editing it keeps the other skill resources in place.

## Open and subscribe

1. Fetch `GetPage({pageId})`. Keep `sessionId`, body `revision` and `metadataRevision` together. The snapshot supplies `markdown`, the ProseMirror `documentJson`, header fields, `role` and `canRename`.
2. Give each tab a separate `clientId`. Append a colon and 10–64 ASCII letters, digits, underscores or hyphens to the account ID. A new watch using the same ID replaces the old watch.
3. Register a `document` subscription on the [page event stream](api.md#page-events), or call `WatchPage` directly, with `pageId`, `clientId`, `sessionId`, `afterRevision` and `afterMetadataRevision`. Resume from the last applied revisions or send an empty session ID for a full snapshot. Preserve 64-bit numbers when decoding JSON.

The WebUI uses the same connection for `shares` and `entry` subscriptions. The `sharing` topic refreshes the owner's member list and share links. Joining, leaving and permission changes also advance the recipient's share cursor. Moving, trashing or restoring a folder advances that cursor for recipients of directly shared descendants. Inside a shared folder the WebUI watches the grant root for changes to its contents. Keep their storage sequences separate from document revisions and presence. On reconnect, restore each view from its own cursor. When a grant is revoked, stop showing the affected content on its subscription error. Other views stay connected.

| Watch frame | Client action |
| --- | --- |
| `batch` | Apply the ordered ProseMirror steps in `stepsJson` from `fromRevision` to `toRevision`. Each step advances the body version by one. Acknowledge your own steps by `clientId`. Ignore batches already applied through the save response. Reconnect on a gap. |
| `page` | Refresh the full snapshot. With the same session and body version, merge the new metadata and permissions while preserving local body edits. On a new session, rebuild the editor from the snapshot and reconcile any unsaved draft. |
| `presence` | Replace the other tabs' and Agents' presence records with `viewers`. The frame's `role` belongs to the caller. |
| Empty | Ignore the 15-second stream heartbeat. |

The server replays available body batches before sending a pending metadata snapshot.

## Save and handle conflicts

### Body

Send `ApplyPageSteps` with `pageId`, `sessionId`, `clientId`, a unique `operationId` and the exact `baseRevision`. Supply either a nonempty `stepsJson` list of encoded steps or the full source body as `markdown`. An explicit empty string clears it. Cloud preserves the header and the supplied source, converting replacements to steps for peers.

Apply the committed batch and snapshot from the reply. If interrupted, retry the identical request. While the batch is retained, the same account gets that batch and the latest snapshot. An ID reused with different input fails.

### Metadata

Call `UpdatePage` with `pageId`, `sessionId`, last known `baseRevision`, exact `baseMetadataRevision` and all three of `title`, `description` and `tags`. Concurrent body changes can advance independently. This operation advances only `metadataRevision` and may reformat YAML or TOML.

| `frontmatterJson` | Additional properties |
| --- | --- |
| Omitted | Keep existing values |
| JSON object encoded as a string | Replace with the supplied properties |
| `"{}"` | Clear |

The reserved keys are `type`, `title`, `name`, `description` and `tags`. A title change renames the file or skill directory atomically and updates an existing skill `name`. A name collision returns `already_exists`.

### Conflicting edits

Before committing, Cloud rechecks access, identity, path, type, modification time and content revision under the owner's storage lock. For `aborted` with `knowledge_page_changed`, read the new snapshot and rebase compatible changes. Keep overlapping edits for review. Simply changing the base version risks overwriting another edit.

## Presence and access changes

`UpdatePagePresence` targets the active watch by `pageId`, `clientId` and `sessionId`. Send the displayed body `revision`, `field`, `mode`, `anchor` and `head`. Use ProseMirror positions in `rich` mode and UTF-16 offsets in `source` mode. The `markdown` field excludes the header. Display positions only for a matching revision. A peer with revision `-1` has no current selection. The optional `draft` previews values for `title`, `description`, `tags` or `frontmatter` without saving them.

Owners and editors can save. Check `canRename` independently because a directly shared root can have a fixed name. Viewers can publish cursors only. Cloud rechecks access on document, presence, storage and sharing changes.

- On a downgrade to `viewer` stop writing and keep the local draft. Rename permission changes also send a snapshot.
- On `not_found` check revocation, deletion or a change of document type. Reauthenticate an expired session.

## Lifetime and capacity

The process caches parsed content, presence and recent operations while watchers are active. After one idle minute it may discard the session. Restarting, switching processes or editing the file externally creates a new session. Committed files persist. Revisions, receipts and cursors are session-local.

| Boundary | Behavior |
| --- | --- |
| 100 steps per validation group | The whole request commits atomically across groups. |
| 500 recent replay steps | Keep a whole batch at the boundary. Older clients receive a snapshot. Memory depends on active documents and retained payloads. |
| [Text limit](limits.md) and owner's quota | Count the full UTF-8 file. The header and delimiters must fit the first 32 KiB. |
| Names and metadata | Names allow 255 UTF-8 bytes including `.md`. Changed descriptions allow 4,000 bytes. Changed tags allow 20 entries of 120 bytes each. |
| Client and operation IDs | Save requests accept 128 bytes each. Invalid fields fail the request. |

## Agent edits

The Agent writes through the ordinary filesystem. For an open document, [`agentfs.Collaboration.BeginAgentEdit`](../../modules/storage/cloud/agentfs/namespace.go) accepts the actor, file ID, Agent name and whole-file UTF-16 range. Call the returned cleanup function, when present, on both success and failure. The service maps a manifest ID to its skill directory and subtracts the header from known body ranges. Presence marks the participant with `agent: true`. An unknown range or an edit touching the header uses `0, 0` for file-level activity.

An external save sends a fresh snapshot. Conditional writes detect intervening saves. Have the agent reread after a conflict. A rapid edit can leave the prior selection immediately before the snapshot. Highlight it only if it matches the actual change.

## Other formats

1. Register an `entry` subscription or call [`AccountStorageService.WatchStorageEntry`](../../modules/account/proto/cloud/v1/account_storage.proto) with the owned or directly shared `entryId`. For inherited access, watch the parent share and filter by file ID. Start at `after: 0`, process in order, reload on `reset` and reconnect with the last `sequence`.
2. Fetch `GET /api/library/content?id=<fileId>` and keep the quoted `ETag`.
3. If `canEditContent` permits, `PUT` replacement bytes at that URL with `If-Match` set to the tag. A 204 returns the new tag. On 412 `version_conflict` fetch again. The format-specific editor handles merging and selections.
