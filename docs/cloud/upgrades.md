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

The billing catalog includes subscription tiers, offers, the optional default tier, and top-up options. Importing a catalog with tiers or top-up options requires the same billing currency. Changes apply to active subscriptions that reference matching tier IDs. Account imports preserve existing subscriptions. Accounts without an active subscription use the destination's current default, including any default selected in a newly imported catalog. Older JSON files that include subscription settings or storage quotas expose a separate billing catalog section in the import preview. The importer resolves inherited storage and tool settings into explicit tier rights. A signup grant in an older backup does not set the fallback tier.

Account exports store `/v1` API key digests. A key restored from a digest continues to authenticate existing clients when the owner opens **Settings → Security**. The page uses `GetAPIKey` with `readOnly` enabled. Explicit rotation or a call to `GetAPIKey` without `readOnly` issues a copyable replacement and invalidates the restored key. Importing an older account record without a key issues a new key and replaces any key on the overwritten account.

The installation backup preserves authenticator enrollment and keeps previously saved recovery codes usable. Account JSON imports for new accounts require setting up the authenticator app on the destination. For existing accounts, imports retain the current authenticator enrollment.

## Start the new release

This release requires a new Cloud database and a separate blob location. Export the selected sections from the previous server **before** switching releases. The v1 JSON backup transfers administration data only. Keep the old database and blobs together if you intend to restart the old binary.

1. Stop the previous instance. Set a fresh `DATA_ROOT`. For PostgreSQL, select an empty database or schema. For S3, select an empty bucket prefix.
2. Start the matching Cloud server and WebUI. Ent creates the [unified file schema](storage.md). An incompatible `files` layout stops initialization before schema changes.
3. Create a bootstrap administrator, preview the v1 backup and import the selected sections. Verify accounts, billing currency, the default tier, model and tool assignments, and runtime settings. Imported legacy page-body limits are discarded. Markdown documents follow the text file limit.
4. Verify sign-in and a file upload. Restart the service and confirm that the imported settings and uploaded file are still available.

For rollback, restore the previous binary, configuration, database and blob location together.

## Client compatibility

Regenerate Connect clients from `proto/cloud/v1/`. The API base is `/api/rpc` and procedure URLs use `/api/rpc/cloud.v1.<Service>/<Method>`. Clients deserialize structured errors as `cloud.v1.ErrorDetail`.

Use `SharingService` for invitations, `AccountStorageService` for storage membership and [PagesService](collaboration.md) for collaborative files. Replace space and pack identifiers with directory or file IDs. Update scripts to use the [current Agent paths](usage.md).

See the [API guide](api.md) for proxy settings and [blob storage](configuration.md#blob-storage) for S3 configuration.

For [local devices](../device-agent/README.md), install Clara Code and run `clara-code device`. Stop the old tray program before switching. Clara Code creates its own installation ID on first login and leaves the previous Device Agent state untouched. Device names, pause settings and `device://` links from the old installation do not carry over. Revoke the old login in Cloud when it is no longer needed.
