# Upgrading Clara Cloud

Read the release notes for changes to configuration, clients, and stored data. Deploy the Cloud binary and embedded WebUI from the same release. Reload open WebUI tabs and update installed PWAs to pick up the new version.

## Back up the installation

Stop Cloud before taking the backup so the database and blob storage represent the same state. Preserve the deployment configuration, including `SECRETS_CONFIG_KEY` and `WEB_SESSION_KEY`. Store key material securely with access limited to the administrators who will restore it.

- With SQLite, take a consistent snapshot of `DATA_ROOT/db.sqlite3`. Checkpoint the stopped database before copying the database file on its own.
- With PostgreSQL, use a database dump or snapshot. Preserve the local deployment directory if it contains other state.
- With `BLOB_BACKEND=localfs`, back up `DATA_ROOT/blobs`. With `BLOB_BACKEND=s3fs`, back up the configured private bucket prefix.

When testing a restore, use a separate database and blob location with the original encryption key. Verify sign-in, conversation history, and file downloads before directing clients to the restored instance.

## Move selected administration settings

Open **Administration → Backup and restore** to download selected accounts, model channels, models and their prices, tool channels, runtime settings, the billing catalog, or log retention settings as JSON. The file stores account password hashes and channel credentials in plaintext. Keep it with your other deployment credentials. Export and import support files up to 32 MiB.

On the destination, sign in as an administrator, select the file and sections, and review the preview before importing. To keep both the destination bootstrap administrator and the source administrator, create the bootstrap account with a different email address. Accounts, channels, and models match by ID. Enable overwrite to replace matching records. Importing runtime settings, the billing catalog, or log retention settings replaces the selected configuration. New retention rules can prune existing logs immediately.

Import model channels alongside models unless the required channels and keys already exist at the destination. A billing catalog requires its referenced tool channels on the destination or in the same import. Tool channel imports require a matching billing currency. OIDC sign-in requires the same issuer, and passkeys require the same relying party ID. The destination uses its own deployment key to encrypt imported credentials. Use the installation backup above to recover conversations, files, sessions, subscriptions, balances, redemption codes, payment preferences, orders, and billing history.

The billing catalog includes subscription tiers, offers, the optional default tier, and top-up options. Importing a catalog with tiers or top-up options requires the same billing currency. Changes apply to active subscriptions that reference matching tier IDs. Account imports preserve existing subscriptions. Accounts without an active subscription use the destination's current default, including any default selected in a newly imported catalog. Older JSON files that include subscription settings or storage quotas expose a separate billing catalog section in the import preview.

Account exports store `/v1` API key digests. A key restored from a digest continues to authenticate existing clients when the owner opens **Settings → Security**. The page uses `GetAPIKey` with `readOnly` enabled. Explicit rotation or a call to `GetAPIKey` without `readOnly` issues a copyable replacement and invalidates the restored key. Importing an older account record without a key issues a new key and replaces any key on the overwritten account.

The installation backup preserves authenticator enrollment and keeps previously saved recovery codes usable. Account JSON imports for new accounts require setting up the authenticator app on the destination. For existing accounts, imports retain the current authenticator enrollment.

## Start the new release

Cloud initializes the current Ent schema on startup and applies supported schema changes. Follow any separate data migration procedure listed in the release notes. Older prerelease storage layouts require the intermediate releases that support them.

If the new release changes persisted data in a way the previous binary cannot read, restore the matching database, blobs, and configuration before restarting the previous version.

### SSH connections

Startup adds the `ssh_enabled` runtime setting with the value `false`. Existing SSH keys, hosts and per-host settings are preserved. To resume SSH access, enable **Administration → Runtime settings → Account → SSH connections**. Restoring runtime settings from a backup made before this switch was introduced leaves SSH disabled.

### Sign-in sessions

New and active sign-in sessions no longer expire. On the first startup, Cloud removes sessions that have already expired and discards the old session lifetime setting. Importing an older settings backup ignores that setting. Update Connect clients to remove references to `RuntimeAccountSettings.session_ttl` and `Session.expires_at`.

### Personal Agent heartbeats

Keep `AGENT_TICK_INTERVAL` set for the first startup after upgrading to preserve a custom interval. Cloud imports it once, including on installations that already have runtime settings. Without a configured interval, Cloud uses `2h`. After startup, you can remove the variable and manage heartbeats in **Administration → Runtime settings → Agent**. Importing an older backup that lacks heartbeat settings preserves the destination's interval and switch.

### Search, speech, and document recognition

Cloud now checks the account entitlement and the selected [tool channel](configuration.md#tool-channels) instance. The deployment-wide switches have been removed. An enabled instance assigned to an account becomes available immediately on upgrade, even if its previous deployment switch was off. Earlier backups remain readable and their old switches are ignored. Existing instance settings and assignments are preserved.

When upgrading from environment variables for search or global Breeze settings, recreate those channels, set prices, and assign them to the appropriate subscription tiers.

### Subscription tiers and balance history

**Select a default tier after upgrading** if you want accounts without an active subscription to receive features and allowances. Open **Administration → Subscriptions** and select **Set as default tier** from the tier menu. The old new-account grant is cleared on upgrade and when importing an older catalog. Subscriptions already granted keep their original validity periods, usage windows, and consumption.

Cloud copies inherited storage limits and tool assignments into each tier, including the previous speech recognition selection when a tier omitted it. Explicitly disabled tools stay disabled. The former base settings no longer grant access. Without a subscription or a default tier, users can read and clean up their files, but cannot increase storage usage. See [Subscriptions and balances](configuration.md#subscriptions-and-balances).

Regenerate Connect clients for the updated billing messages. `BillingCatalog.default_tier_id` selects the fallback. Remove references to `base`, `inherit_storage`, and tool `inherit`. Use `BillingOverview.default_plan` for the effective fallback and `subscription` for the actual subscription. Check `storage_disabled` in `BillingRights` and `GetUsageResponse` before interpreting a zero capacity as unlimited.

The old per-account monthly token limit is retired. Monthly token usage remains available through `GetUsage`. Balance history includes prior account adjustments and model deductions. Historical entries may lack the model alias and balance after the transaction.

### File IDs

Cloud assigns `libfile_` IDs to existing files and directories on startup and updates stored attachment paths. Reopen previously bookmarked files from the library to get their current URLs. Request fresh transfers and reopen images referenced by old numeric paths. External Connect clients must regenerate their bindings for the string `FileAttachment.file_id` field.

### Library sorting

Startup builds natural sort keys for existing library entries and removes the opening history used for recommendations. Favorites are preserved. Clients using `GET /api/library/entries` should remove `view=recommended` and restart pagination after upgrading.

### Skill and sticker packs

The first startup of the pack-only release permanently deletes standalone Cloud skills and stickers, including old single-skill shares. Export any standalone items you need before upgrading and import them into packs after the upgrade. Existing packs and conversation attachments remain available. Storage reclaims unreferenced blobs after the `BLOB_GRACE` interval.

### Sharing invitations

Cloud removes unaccepted email invitations on startup. Current members keep their access and role. Resource owners can create invitation links for recipients who had yet to join.

## File search metadata

The first startup removes body-only terms from the file and Wiki indexes and drops the search copies of page and memory bodies. It extracts document labels from cached file headers, including files in the trash. Original files and revisions stay intact. The migration runs in batches before requests are served and can be retried on restart. It uses the database alone. Large indexes may increase the first startup time. Freed database pages can be reused without compacting the database.

## Client compatibility

External Connect clients regenerate from `proto/cloud/v1/` and use `/api/rpc` as the base URL. Explicit procedure URLs and reverse-proxy routes use `/api/rpc/cloud.v1.<Service>/<Method>`. Clients deserialize structured errors as `cloud.v1.ErrorDetail`.

Use `SharingService` to create, list, edit, revoke, preview, and accept invitations. Clients continue to use `AccountStorageService` and `KnowledgeSpacesService` for member management and resource access.

See the [API guide](api.md) for current endpoint paths and reverse proxy setup. See [storage configuration](configuration.md#blob-storage) before changing S3 endpoints or credentials.

### Desktop protocol v2

Deploy the Cloud binary and matching WebUI together. Startup adds the enabled column to desktop device records. Install [Device Agent](../device-agent/README.md) separately and authorize each computer from its tray. Previous device chat clients cannot connect to version 2. Cloud no longer serves the desktop chat or desktop model relay endpoints. Existing local Code settings, credentials and transcripts are neither imported nor deleted.
