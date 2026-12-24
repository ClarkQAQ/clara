# Cloud file storage

A library entry has one stable public ID. A page or a long-term memory occupies one Markdown file. A skill occupies one directory and its manifest. The same storage operations create, share, move, copy, trash, and restore these entries and ordinary files.

## Database layout

The [Cloud Ent schema](../../ent/cloud/schema) defines 93 application tables. The unified layout replaces the nine `wiki_*` tables, `asset_changes`, `index_documents`, and `special_files` with the file tree and its indexes. Two archive tables track background work. Cloud stores active plans in `conversation_plans` and heartbeat results in `agent_tick_runs`. Clara Code uses a separate [session schema](../../ent/code/schema). The `sessions` table stores login sessions in Cloud and conversation checkpoints in Code.

| Tables | Responsibility |
| --- | --- |
| `files` | One row per live file or directory. Internal integer ID, public `libfile_` ID, owner, creator, namespace, byte path and path hash, parent ID, mode, timestamps, optional digest, source, user metadata, metadata revision, derived labels and sorting fields. |
| `blobs` | Content digest, byte length, CRC, lifecycle timestamps and decoded image metadata. Bytes live in local storage or S3. Multiple files can share one immutable object. |
| `storage_terms` | Weighted, deduplicated tokens for file names, paths, metadata values and document labels. |
| `storage_changes` | Ordered file changes, revisions and paths for incremental refresh. |
| `storage_grants`, `share_links`, `share_link_claims`, `share_link_removals` | Accepted grants, invitations and their lifecycle. A descendant inherits the highest applicable role. |
| `library_bookmarks` | Account favorites tied to file identity. |
| `trash_items`, `trash_files` | Recyclable subtrees and their original identities, metadata and object references. |
| `chat_file_uploads`, `conversation_file_references` | Idempotent attachment uploads and conversation access to live entries. |
| `blob_transfers`, `archive_jobs`, `archive_objects` | File transfers, archive jobs and pending object reservations that protect an import until publication or cleanup. |

The ordinary library uses the empty namespace. The other namespaces isolate account instructions, resident instructions, the account memory file and home greetings. A unique index on owner, namespace and path hash supports exact lookup. The query also checks the byte path. Directory listings use parent IDs. Ordered subtree scans can resume by file ID.

`account_id` identifies the owner whose storage quota and grants apply. `creator_id` records the account that created the entry, including an editor writing through a shared folder. Renames, moves, in-place overwrites and trash restoration preserve the creator. A copy or extracted entry records the account making the copy or extracting the archive.

Older live and trashed entries have an empty creator ID because their change history only records the owner. The WebUI uses the owner's name for those entries without writing a creator ID. Deleting a collaborator's account leaves the recorded creator ID on the owner's files, so clients can distinguish those files from entries that never recorded a creator.

## Chat attachments

`account_preferences.chat_folder_id` stores the public ID of the selected library folder. The account lock serializes folder creation and filename allocation. On first use Clara reuses or creates `/对话文件` and binds it by ID. If a file occupies that path, Clara adds a numeric suffix to the directory name. Deleting the selected folder or an ancestor clears the binding in the same transaction. Changing this setting leaves existing files in place.

The Agent stages new deliverables under `local:///outputs/` in a namespace scoped to the conversation. Sending one with `file_send` or `message_send` publishes the same node in the account's chat folder. Unsent outputs are discarded when the turn ends unless it can be resumed. Files sent from existing library paths retain their IDs and locations, including in projects.

Chat uploads and published files use the ordinary library namespace. `library_hidden` hides unfinished uploads and temporary conversation files from ordinary listings. Clara resolves the destination again when the upload is sent or the temporary conversation is saved. The Agent resolves `/files/<public-id>/<name>` against the live entry and its grants. A reference records the conversation and submission that use the file. Removing a visible attachment moves the original entry to the library trash. A trash row identifies its subtree by item ID and path hash.

## Account language and home greetings

`account_preferences.locale` stores `en`, `zh-CN`, or an empty string for an unset language. Schema migration initializes existing rows with an empty language and `locale_version` of zero. The [language preference RPC](api.md#account-language-and-home-greetings) uses this version independently of the calendar, appearance, sidebar and composer versions.

Cloud reads the account language when sending an email change code, delivering a change notice to the previous address, confirming a Telegram pairing or generating a checkout link. An unset language uses Simplified Chinese. The [server message catalog](../../internal/i18n) supplies the text. The `email_change_notices` queue stores the account, previous address, expiration and next attempt time, so each retry can use the latest language. Pairing records and billing orders retain their original identifiers and state across language changes.

The `home_greetings` namespace stores `/GREETINGS.txt` for each account. Cloud trims each line and skips blank lines when comparing the complete list with the [built-in greetings](../../internal/blob/defaults/greetings.txt). Any difference in the resulting text, count or order makes the entire list custom. Reading a missing or blank file restores the defaults. Changing the language leaves the greeting file, instructions and other workspace content untouched.

## Recognition and editing

| Library path | Recognition | Title |
| --- | --- | --- |
| `/Research/Notes.md` | `type: page` | `Notes` |
| `/Research/Preferences.md` | `type: memory` | `Preferences` |
| `/Research/Review/SKILL.md` | `type: skill`, or an untyped manifest with a name or title | `Review` |

The file header can use YAML or TOML. Recognition reads the first 32 KiB including delimiters. This bounds the metadata read on the upload, search and archive paths. The remaining bytes are the document body. A plain Markdown file, an unrecognized header or a root-level skill manifest remains an ordinary file. The editor checks the complete file against the text file size setting.

The path determines the title on raw writes. A skill's existing `name` follows its directory as well. Renaming in the editor moves the entry. Copies and conflict renames get a matching title at their destination. The server refreshes the derived `media_class` and `okf_header` fields from the actual file. Skill discovery uses the directory's copy of the manifest labels. Agent tools access the real manifest and companion files.

For long-term memory, use any library folder. The Agent opens the library at `/mnt`. The virtual `/MEMORY.md` and `/AGENTS.md` resolve to account settings. Project instructions resolve to the real `AGENTS.md` in the project folder. See [workspace behavior](usage.md) for project and shared paths.

[Live editing](collaboration.md) keeps cursors, selections and step history in memory. A committed edit updates the file and its metadata in one transaction. A page has no separate attachment tree, comments or version history.

## Search and image metadata

Catalog search uses names, paths, decoded user metadata values and selected frontmatter fields. The cached labels are type, title, name, description and tags. Body-only changes leave the term index intact. Full-text tools such as `grep` read the file bytes, including the header, through the caller's authorized view. Batches release the database transaction before object reads. A result cursor allows the caller to continue.

Cloud records dimensions, supported EXIF fields and an optional `blurhash` in `blobs.image_meta` when it first stores an image. File copies, shared views and trash snapshots reuse the digest's metadata. Existing digests keep their original metadata, including on repeat uploads. No backfill runs on startup, listing, download or thumbnail generation. The metadata stays out of the search index.

For inputs within the effective image byte and source pixel settings, Cloud decodes one frame with the same codecs used for thumbnails. The encoder in `internal/blob/blurhash.go` samples a 32 by 32 grid in normalized coordinates to keep transform work independent of resolution. It composites transparency over neutral gray, applies EXIF orientation and encodes four horizontal and three vertical [BlurHash components](https://github.com/woltapp/blurhash/blob/master/Algorithm.md) in 28 characters. The original image and its dimensions remain unchanged. Invalid EXIF, unsupported formats and failed frame decoding leave any available dimensions intact. An absent hash does not prevent storage. Sticker delivery uses the original image and the selected channel's send mode.

## Library grid previews

The catalog reads page, memory and skill titles and descriptions from `files.okf_header`. No document body or editor is needed. Folder previews use the same access predicates as the catalog. The store batches parent IDs in groups of 100 (`fileBatchSize`) to bound SQL parameters and processes every group. Within each parent, the query ranks eligible direct children by modification time and then row ID, both descending. Only the three visible layers of the stack are returned. A child directory never contributes descendants. An empty stack uses the folder icon.

Trash previews resolve the root and its immediate children within the account's unexpired `trash_files` snapshot. The trash item ID distinguishes successive deletions of the same path. Restoration, purge and expiry end access to that snapshot.

For each thumbnail request Cloud resolves the authorized file or snapshot before consulting the cache. The effective image byte and pixel settings apply to the source. The image normalizer decodes a still frame, preserves the aspect ratio and transparency, and applies the stored EXIF orientation. The fixed 512-pixel edge in `internal/blob/thumbnail.go` supplies roughly two pixels per CSS pixel on a desktop tile. It affects only the rendition. Larger originals remain available through normal transfers.

Each store has a separate in-memory thumbnail cache keyed by content digest and the effective pixel setting. Concurrent loads of a rendition share work. The `Blob` policy in `internal/cache/policy.go` budgets 32 MiB for encoded images, charges at least 4 KiB per entry for overhead and expires entries five minutes after insertion. Eviction frees memory and the next request can regenerate the image. No derived file is persisted or counted against account storage.

## Archive jobs

The [archive API](api.md#library-transfers) streams the file tree through a disk-backed index. Archive comments carry optional versioned user metadata. Clara identifies file types from the extracted paths and headers, including archives created by other programs.

Extraction records the source file ID and revision in the job directory. The worker verifies the source and the destination folder's write permissions before reading and again at publication. It wraps the contents in a folder named after the source unless the archive already contains a single matching top-level folder. If another write takes the chosen name, the worker selects a new number before publishing.

For direct import jobs, one conflict decision applies to the batch and a matching overwrite retains the file ID. The server commits the complete result or rolls it back. Staged objects remain subject to cleanup. S3 export uploads the completed archive before making it downloadable. See [disk use and expiry](configuration.md#archive-storage) and [processing limits](limits.md#archive-processing).
