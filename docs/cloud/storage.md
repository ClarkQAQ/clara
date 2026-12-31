# How Cloud stores files

For an installation backup, follow [the restore procedure](upgrades.md#back-up-the-installation). For backend selection and credentials, see [blob storage](configuration.md#blob-storage). This guide follows a file from upload to deletion.

## Database layout

A file or directory has a stable public `libfile_` ID. Its location, permissions and content can change independently. Multiple entries may reference the same immutable bytes in local storage or S3. Pages and memories occupy individual Markdown files. A skill occupies a directory with a manifest.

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

The [Cloud Ent schema](../modules.md#contracts-and-data) replaces the earlier `wiki_*`, `asset_changes`, `index_documents` and `special_files` layout. Use the [migration procedure](upgrades.md#start-the-new-release) for older installations. Other tables include `conversation_plans` for active plans and `agent_tick_runs` for heartbeat results. The Cloud `sessions` table holds logins. [Code's independent schema](../../modules/coding/schema/code) uses the same name for conversation checkpoints.

### Paths and identity

Ordinary files use the empty namespace. Separate namespaces hold instructions for each agent, account memory and home greetings. Exact lookup uses the unique owner, namespace and path hash and verifies the raw path. Directory queries use parent IDs. Subtree walks resume by file ID.

- `account_id` owns the entry and determines grants and quota.
- `creator_id` records who created it, including editors in a shared folder. Move, rename, in-place overwrite and restore preserve the creator. Copy and extraction record the actor creating the new entry.
- Entries predating creator tracking, including trash, have an empty creator. Clients fall back to the owner without modifying storage. Removing a collaborator leaves their ID on files owned by others so clients can distinguish an unresolved creator.

## Chat attachments

1. **Choose a destination.** `account_preferences.chat_folder_id` tracks the preferred folder. The account lock serializes folder creation and filename allocation. On first use Cloud reuses or creates `/对话文件`, adding a number if a file occupies that path. Deleting the folder or an ancestor clears the binding atomically. Changing the destination leaves older files where they are.
2. **Stage an upload.** The ordinary namespace hides unfinished and temporary files with `library_hidden`. Cloud resolves the destination again on send or when saving a temporary chat.
3. **Publish agent output.** Each conversation stages files under `local:///outputs/`. A Markdown file link in an ordinary chat or a `clara__message__send` attachment in a personal chat publishes the same node in the chat folder. Existing library files keep their IDs and locations. Unsent outputs are removed at turn end unless the turn is resumable.
4. **Resolve references.** A reference records the conversation and submission. `/files/<public-id>/<name>` resolves against the live entry and current grants. Removing a visible attachment trashes the original. Item ID and path hash identify the snapshot subtree.

### Branch history

A branch copies messages through its selected boundary. Inherited messages keep an empty `turn_id` and a local `display_group_id` derived from the source turn or group. The group survives pagination and another branch. A retry binds the input and its attachments to the new run. Each copied assistant file stores the original Markdown target in `attachment_link_id`, independently of the local message key and the library file ID.

At startup, Cloud fills missing groups in the inherited part of ordinary chats. It reads 100 conversations or messages per batch to bound query size, continues through every page and commits each conversation separately. A restart skips completed conversations. The upgrade preserves message keys, bodies, attachment data and send relationships. It checks historical links against exact message keys derived from the known branch chain. If the chain is incomplete and the key cannot be verified, the original text and file remain available separately.

## Recognition and editing

| Library path | Recognition | Title |
| --- | --- | --- |
| `/Research/Notes.md` | `type: page` | `Notes` |
| `/Research/Preferences.md` | `type: memory` | `Preferences` |
| `/Research/Review/SKILL.md` | `type: skill`, or an untyped manifest with a name or title | `Review` |

To classify a file, Cloud reads up to 32 KiB of YAML or TOML front matter including delimiters. This bounds metadata reads on upload, search and archive paths. Plain Markdown, unknown headers and a manifest in the library root stay ordinary files. The [text limit](limits.md) applies to the full document.

The path determines the title for raw writes. A skill's existing `name` follows its directory. Editor renames move the entry. Copies and conflict renames adopt the destination title. Cloud derives `media_class` and `okf_header` from content and copies manifest labels to the skill directory for discovery. Tool reads access the actual manifest and supporting files.

The agent sees the library at `/mnt`. Topical memories can live in any folder. Virtual `/MEMORY.md` and `/AGENTS.md` resolve to account settings, while project rules use a real `AGENTS.md` inside the project. See [instructions and memory](usage.md#instructions-and-memory).

[Live editing](collaboration.md) keeps selections, presence and recent steps in memory. A save commits content and metadata together. Pages have no separate attachment tree, comments or persistent revision history.

## Search and image metadata

`clara__library__list` supports metadata search. The catalog indexes names, paths, decoded metadata values and the header's type, title, name, description and tags. Editing only the body leaves those terms unchanged. `clara__library__search` searches file bytes including headers through the caller's authorized view. Each batch releases the database transaction before object reads. Follow the result cursor until exhausted.

On first ingestion, `blobs.image_meta` records dimensions, supported EXIF and an optional `blurhash`. Copies, shares, trash and repeat uploads reuse metadata by digest. Startup, listing, downloads and thumbnail requests do not backfill older digests. Search excludes image metadata.

Within the source byte and pixel limits, the [encoder](../../pkg/tool/fs/image/blurhash.go) decodes one frame, samples a normalized 32 × 32 grid, composites transparency over neutral gray and applies EXIF orientation. Four horizontal and three vertical [BlurHash components](https://github.com/woltapp/blurhash/blob/master/Algorithm.md) give a 28-character placeholder. Invalid EXIF, unsupported content or decoding failure leaves available dimensions intact. Storage can succeed without a hash. The original stays available for downloads and sticker delivery.

## Library grid previews

| Request | Data source and behavior |
| --- | --- |
| Page, memory or skill | Read title and description from `files.okf_header` without loading the body. |
| Folder cover | Apply catalog access checks to direct children. Sort eligible files by descending modification time, then descending row ID. Return the three visible layers or a folder icon. SQL groups parent IDs in batches of 100 (`fileBatchSize`) and processes every group. |
| Trash | Use the root and immediate children from the account's unexpired `trash_files` snapshot. The item ID distinguishes repeat deletions. Restore, purge or expiry ends access. |
| Thumbnail | Authorize the live entry or snapshot before cache lookup. Enforce source byte and pixel limits. The [normalizer](../../modules/storage/cloud/thumbnail.go) preserves proportions and transparency, applies EXIF orientation and bounds the still rendition to a 512-pixel edge, roughly twice the desktop tile size. |

The per-store cache keys by digest and effective pixel setting. Concurrent requests share one render. The [Blob policy](../../internal/cache/policy.go) budgets 32 MiB, accounting for at least 4 KiB per entry. Entries expire five minutes after insertion. Evicted images can be regenerated. Renditions consume no persistent quota. See the [preview endpoints](api.md#library-grid-previews).

## Archive jobs

The [archive API](api.md#archive-jobs) walks a disk-backed index. ZIP comments carry optional versioned user metadata. Extracted paths and headers determine file types, including for third-party archives.

- **Extraction** records source ID and revision in the job directory. The worker rechecks the source and destination permissions before reading and at publication. It adds a wrapper unless the sole top-level folder already matches the archive name. A concurrent collision selects another number.
- **Direct import** applies one conflict decision to the batch. Matching overwrites retain file IDs. The complete result commits or rolls back. Staged objects remain eligible for cleanup.
- **S3 export** finishes uploading before exposing the download. Plan for [disk space and expiry](configuration.md#archive-storage) and [archive limits](limits.md#archive-processing).

## Account language and home greetings

`account_preferences.locale` accepts `en`, `zh-CN` or an empty preference. Existing rows start with an empty value and `locale_version` zero. [Locale updates](api.md#account-language-and-home-greetings) advance independently of calendar, appearance, sidebar and composer versions.

Email change codes and notices, pairing confirmations and checkout links use the current [outbound catalog](../../internal/i18n) at delivery time, falling back to Simplified Chinese. `email_change_notices` stores the account, previous address, expiry and next attempt. A retry can use the latest language. Pairing and order IDs and state stay unchanged.

The `home_greetings` namespace holds `/GREETINGS.txt`. Cloud trims lines, skips blanks and compares the entire sequence to the [built-in greetings](../../modules/storage/cloud/defaults/greetings.txt). Any text, count or order change makes the list custom. Reading a missing or blank file restores the defaults. Language changes leave files and instructions untouched.
