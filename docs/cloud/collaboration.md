# Collaborative library documents

[PagesService](../../proto/cloud/v1/pages.proto) edits Markdown files in the library. Use an authenticated [Connect client](api.md) at `/api/rpc`. The methods below use the JSON field names from the generated client.

| `kind` | Stored document | `pageId` |
| --- | --- | --- |
| `page` | `<title>.md` with `type: page` | File ID |
| `memory` | `<title>.md` with `type: memory` | File ID |
| `skill` | `<title>/SKILL.md` | Skill directory ID |

`CreatePage` accepts a writable folder's `parentId`, or `root`, and defaults to `page`. An existing skill manifest can declare `type: skill` or omit the type and supply a title or name. Editing the manifest leaves the other files in the directory intact. The stable ID survives moves and renames. Copies have new IDs.

## Open and subscribe

1. Call `GetPage({pageId})`. Keep the returned `sessionId`, body `revision` and `metadataRevision` together. The snapshot contains the Markdown body in `markdown`, a ProseMirror document in `documentJson`, the frontmatter fields, the effective `role` and `canRename`.
2. Assign each open tab a `clientId` made of the authenticated account ID, a colon and a unique suffix of 10–64 ASCII letters, digits, underscores or hyphens. A second watch with the same ID replaces the first.
3. Start `WatchPage` with `pageId`, `clientId`, `sessionId`, `afterRevision` and `afterMetadataRevision`. Reconnect with the last applied versions. Sending an empty session ID requests a complete snapshot.

| Watch frame | Client action |
| --- | --- |
| `batch` | Apply the ordered ProseMirror steps in `stepsJson` from `fromRevision` to `toRevision`. Each step advances the body version by one. Acknowledge your own steps by `clientId`. Ignore batches already applied through the save response. Reconnect on a gap. |
| `page` | Refresh the full snapshot. With the same session and body version, merge the new metadata and permissions while preserving local body edits. On a new session, rebuild the editor from the snapshot and reconcile any unsaved draft. |
| `presence` | Replace the other tabs' and Agents' presence records with `viewers`. The frame's `role` belongs to the caller. |
| Empty | Ignore the 15-second stream heartbeat. |

Replayable body batches arrive before a pending metadata snapshot. Preserve 64-bit revisions when decoding JSON.

## Save and handle conflicts

**Body edits.** Send `ApplyPageSteps` with `pageId`, `sessionId`, `clientId`, a unique `operationId` and the exact `baseRevision`. Supply either a nonempty list of JSON-encoded steps in `stepsJson` or the complete source body in `markdown`. An explicit empty string clears the body. The server converts source replacements to steps for other editors and saves the supplied Markdown. A body edit preserves the header. The reply includes the committed batch and current snapshot.

Retry an interrupted operation with the identical request. While its batch is retained, a retry by the same account returns the original batch and the latest snapshot. Reusing the ID with different input fails.

**Metadata edits.** Send `UpdatePage` with `pageId`, `sessionId`, the last known `baseRevision`, the exact `baseMetadataRevision`, and all of `title`, `description` and `tags`. A concurrent body edit can advance the body version independently. Omit `frontmatterJson` to preserve extra properties, send a JSON object string to replace them, or send `"{}"` to clear them. The keys `type`, `title`, `name`, `description` and `tags` are reserved. Saving metadata increments only `metadataRevision` and can reformat the YAML or TOML header.

A title change renames the file or skill directory in the same transaction. An existing skill `name` follows the title. A collision returns `already_exists`. Before committing, the server checks permissions and the identity, path, type, modification time and content revision of the file again under the owner's storage lock. A stale edit returns `aborted` with reason `knowledge_page_changed`. Read the latest snapshot, rebase compatible changes and retain overlapping edits for review. Never resend an old replacement with a newer base version without reconciling it.

## Presence and access changes

`UpdatePagePresence` targets the active watch by `pageId`, `clientId` and `sessionId`. Send the displayed body `revision`, `field`, `mode`, `anchor` and `head`. Use ProseMirror positions in `rich` mode and UTF-16 offsets in `source` mode. The `markdown` field excludes the header. Display positions only for a matching revision. A peer with revision `-1` has no current selection. The optional `draft` previews values for `title`, `description`, `tags` or `frontmatter` without saving them.

File and folder grants determine access. Owners and editors can save. Check `canRename` before editing the title because a directly shared root can allow body edits while keeping its name fixed. Viewers can send cursors but cannot publish drafts. Watches recheck account and file access on activity and every 500 ms. On downgrade to `viewer`, stop writes and preserve unsaved edits locally. A change to rename permission also triggers a snapshot. Revocation, deletion or loss of a supported document type ends the stream with `not_found`. An expired login requires reauthentication.

## Lifetime and capacity

Each Cloud process caches a document's parsed body, frontmatter, presence and recent batches in memory. Watchers keep the session active. After one idle minute the server can discard it. A restart, a different process, or an external change to the file version starts a new session. The committed file persists. Session revisions, operation receipts and cursors have no persistent history.

The server validates long requests in groups of 100 steps and commits the entire request atomically. The replay window keeps the latest 500 steps, retaining a whole batch across the boundary. A client outside that window receives a complete snapshot. These batch sizes do not cap the number of edits. Memory use depends on the open documents and retained step payloads.

The [configured text file limit](limits.md) applies to the complete UTF-8 file including its header. The owner’s storage quota also applies. The library recognizes headers within the first 32 KiB, including delimiters. Metadata saves must fit that header budget. File and directory names allow up to 255 UTF-8 bytes including any `.md` suffix. Changed descriptions allow 4,000 UTF-8 bytes and changed tag lists allow 20 entries of up to 120 UTF-8 bytes each. Save requests accept client and operation IDs up to 128 bytes each. Invalid fields fail the request.

## Agent edits and other formats

The Agent writes through the ordinary filesystem. For an open document, [`agentfs.Collaboration.BeginAgentEdit`](../../internal/agentfs/namespace.go) accepts the actor, file ID, Agent name and whole-file UTF-16 range. Call the returned cleanup function, when present, on both success and failure. The service maps a manifest ID to its skill directory and subtracts the header from known body ranges. Presence marks the participant with `agent: true`. An unknown range or an edit touching the header uses `0, 0` for file-level activity.

Conditional writes detect intervening saves. On conflict the Agent must reread the current file. An external save refreshes open editors through a new session snapshot. When an Agent edit starts and ends between watch reads, an existing watcher can receive its original selection immediately before the snapshot. Highlight a resulting change only when the old selection matches the actual edit.

For a non-text editor, use [`AccountStorageService.WatchStorageEntry`](../../proto/cloud/v1/account_storage.proto) with the owned or directly shared `entryId`. For inherited access, watch the shared folder and filter changes by the file ID. Start with `after: 0`, reload on `reset`, process changes in order and reconnect with the last `sequence`.

Fetch the file with `GET /api/library/content?id=<fileId>` and keep the quoted `ETag`. When `canEditContent` permits, send the replacement bytes to the same URL with `PUT` and `If-Match` set to that tag. Success returns HTTP 204 and the new tag. HTTP 412 with `version_conflict` requires a fresh read. This interface provides whole-file conflict detection. A format-specific editor supplies its own merge and selection logic.
