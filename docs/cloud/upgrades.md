# Upgrading Clara Cloud

Read the release notes for changes to configuration, clients, and stored data. Deploy the Cloud binary and embedded WebUI from the same release. Reload open WebUI tabs and update installed PWAs to pick up the new version.

## Back up the installation

Stop Cloud before taking the backup so the database and blob storage represent the same state. Preserve the deployment configuration, including `SECRETS_CONFIG_KEY` and `WEB_SESSION_KEY`. Store key material securely with access limited to the administrators who will restore it.

- With SQLite, take a consistent snapshot of `DATA_ROOT/clara-ent.sqlite3`. Checkpoint the stopped database before copying the database file on its own.
- With PostgreSQL, use a database dump or snapshot. Preserve the local deployment directory if it contains other state.
- With `BLOB_BACKEND=localfs`, back up `DATA_ROOT/blobs`. With `BLOB_BACKEND=s3fs`, back up the configured private bucket prefix.

When testing a restore, use a separate database and blob location with the original encryption key. Verify sign-in, conversation history, and file downloads before directing clients to the restored instance.

## Start the new release

Cloud initializes the current Ent schema on startup and applies supported schema changes. Follow any separate data migration procedure listed in the release notes. Older prerelease storage layouts require the intermediate releases that support them.

If the new release changes persisted data in a way the previous binary cannot read, restore the matching database, blobs, and configuration before restarting the previous version.

## Client compatibility

External Connect clients regenerate from `proto/cloud/v1/` and use `/api/rpc` as the base URL. Explicit procedure URLs and reverse-proxy routes use `/api/rpc/cloud.v1.<Service>/<Method>`. Clients deserialize structured errors as `cloud.v1.ErrorDetail`.

See the [API guide](api.md) for current endpoint paths and reverse proxy setup. See [storage configuration](configuration.md#blob-storage) before changing S3 endpoints or credentials.
