# Back up and upgrade Clara Cloud

Check the [release notes](../../CHANGELOG.md) and identify your storage layout before replacing a server.

| Goal | Procedure |
| --- | --- |
| Recover accounts, sessions, conversations, files and billing history together | [Back up the installation](#back-up-the-installation) |
| Copy selected configuration to another instance | [Export and import administration settings](#move-selected-administration-settings) |
| Upgrade from a split database or the previous file layout | [Migrate to a fresh installation](#start-the-new-release) |
| Update existing integrations or desktop clients | [Client compatibility](#client-compatibility) |

## Back up the installation

Stop Cloud so the database and blobs describe the same point in time. Preserve the deployment configuration, including `SECRETS_CONFIG_KEY`, `WEB_SESSION_KEY` and the original `BILLING_CURRENCY`.

### With the bundled Compose file

The default [Compose installation](README.md#deploy-with-docker-compose) stores SQLite, local blobs and its generated `.env` in the `data` volume. Run the following in the Compose project directory, choosing a new archive name for each backup. Keep the host's `compose.yaml` and any host `.env` alongside the backup.

```sh
docker compose stop cloud
docker compose run --rm --no-deps -T --entrypoint tar cloud -C /data -czf - . > clara-data.tar.gz
tar -tzf clara-data.tar.gz
docker compose start cloud
```

Check the listing for `.env`, `db.sqlite3` and `blobs/`. To test recovery with the same release and currency, restore into a **new** Compose project with an empty volume. This example uses the project name `clara-restore` and a different host port.

```sh
docker compose -p clara-restore run --rm --no-deps -T --entrypoint tar cloud -C /data -xzf - < clara-data.tar.gz
CLARA_PORT=8091 docker compose -p clara-restore up -d
```

Open [the restored instance](http://localhost:8091). Check sign-in, conversation history and a file download. Use `docker compose -p clara-restore down` to stop that test instance. The original project continues to use its own volume.

### With other storage settings

| Component | Include in the same backup |
| --- | --- |
| SQLite | Snapshot `DATA_ROOT/db.sqlite3` consistently. Checkpoint the stopped database before copying that file alone. |
| PostgreSQL | Take a dump or snapshot and preserve any local deployment state. |
| `BLOB_BACKEND=localfs` | Save `DATA_ROOT/blobs`. |
| `BLOB_BACKEND=s3fs` | Back up the configured private bucket prefix. |

Test restoration against separate database and blob locations with the original deployment keys. External databases and buckets need their own backups even if Cloud runs under Compose.

## Move selected administration settings

Use **Administration → Backup and restore** for a v1 JSON transfer within the [general file size limit](limits.md#defaults-and-scope). Select accounts, channels, models and prices, runtime settings, billing catalog or log retention. The JSON includes password hashes and plaintext channel credentials. A complete installation backup is needed for conversations, files, sessions, subscriptions, balances, redemption codes, payment preferences, orders and billing history.

1. Export the selected sections from the source. If keeping both administrators, use a distinct email for the destination's first account.
2. Sign in to the destination as an administrator. Select the file and sections for preview. Accounts, channels and models match by ID. Enable overwrite to replace matching rows.
3. Check dependencies below. Importing runtime settings, billing catalog or retention replaces the entire selected configuration. A new retention policy may prune existing logs immediately.
4. Import and check the affected accounts. The destination encrypts credentials using its own deployment key.

| Section | Check before import |
| --- | --- |
| Models | Include their channels unless matching channels and credentials already exist. |
| Tools and catalog | Tool channels and catalogs containing tiers or top-ups need a matching currency. Include referenced tools or create them first. |
| Subscriptions | The catalog includes tiers, offers, the optional default and top-ups. Updated tier IDs affect active subscriptions that reference them. Account imports preserve existing subscriptions. Other accounts use the destination default, including a newly imported default. |
| File format | Preview and import accept current v1 fields only. A removed field in any section rejects the complete file, even if that section is deselected. |
| Sign-in | Use the same OIDC issuer and passkey relying party ID. Account imports retain current authenticator enrollment for existing users. New users set it up again. A complete installation restore preserves enrollment and recovery codes. |

Older v1 channels that omit `kind` still use API keys in `keys[].secret`. If a file contains removed fields, convert it before upgrading using an isolated installation of a release that can read it. Preview and import all dependent sections together. Check heartbeat settings, the fallback tier, explicit rights, storage quotas and channel and model limits. Export the updated sections and preview the new file on the destination. Keep the original backup until you have verified the result.

Account exports store API key digests. A restored digest can authenticate existing clients. **Settings → Security** uses `GetAPIKey` with `readOnly` to preserve it. Explicit rotation or a call without that flag replaces a digest-only key. Overwriting an account from an older record without a key also issues a new one.

### Transfer Codex authorizations

Select **Model channels** and **Model** together to move [Codex OAuth channels](configuration.md#codex-oauth-channels) with their managed models and prices. Use a destination release that understands Codex channels. The format remains v1.

- Each `model_channels[]` entry with `kind` set to `openai-codex` contains all saved credentials, even disabled ones. Each `keys[]` row keeps its ID, name and enabled state. Its `codex` object contains `account_id`, plaintext `access_token` and `refresh_token`, `expires_at` in Unix milliseconds and `reauth_required` when set. The export excludes unsaved login drafts.
- The channel retains its model IDs, custom headers and parameters. The `models` section preserves candidate order, credential references, active selection, failover mode, access switches and prices.

Preview and import work without contacting OpenAI. By default, matching IDs are skipped. Select **Overwrite existing records** to replace them. A destination change after preview, including an automatic credential refresh, can invalidate the preview. Cloud returns HTTP 409 with `backup_changed` and an updated preview. Review it and confirm again.

The destination encrypts imported credentials with its own `SECRETS_CONFIG_KEY`. Test the managed model after import. Cloud refreshes an expired access token on first use. Rotation on the source after export can invalidate the saved refresh token. If the credential shows **Reauthorization needed**, use **Reauthorize** on the existing row and save the channel.

## Start the new release

For a **compatible layout**, back up the installation, then replace the server and embedded web app together. With the bundled Compose file, run `docker compose pull cloud` followed by `docker compose up -d`. Check `docker compose ps` and `/api/health`. Reload browser tabs and update installed web apps.

For an **older, incompatible layout**, export administration data before switching. The unified file schema requires a fresh database and distinct blob location. Cloud stops initialization before changing an incompatible `files` table.

1. Stop the previous instance. Keep its database, objects and binary together. Select a fresh `DATA_ROOT`, an empty PostgreSQL database or schema if applicable, and a new S3 prefix if applicable. With Compose, use a new project name for a separate volume.
2. Start the matching server and web app. Ent creates the [current schema](storage.md#database-layout).
3. Create the bootstrap administrator and import the selected settings. Confirm currency, accounts, default tier, model and tool assignments and runtime settings. Markdown uses the text file limit.
4. Test sign-in and upload a file. Restart and verify that settings and file persist.

For rollback, restore the prior release, configuration, database and object store together.

## Client compatibility

- Regenerate clients from [the current contracts](../modules.md#contracts-and-data). Procedures use `/api/rpc/cloud.v1.<Service>/<Method>` and structured errors use `cloud.v1.ErrorDetail`. Check [proxy routes](api.md#reverse-proxies-and-the-webui).
- Use `SharingService` for invitations, `AccountStorageService` for membership and [PagesService](collaboration.md) for editing. Replace space and pack IDs with file or directory IDs and update [agent paths](usage.md#files-memory-and-connected-devices).
- If you used the standalone Device Agent, quit it and start the [Clara Code connector](../device-agent/README.md). Clara Code uses its own installation ID and leaves the old program's state untouched. Recreate names, pause settings and `device://` links. Revoke the old login when finished. If you already use `clara-code device`, switching to the Windows tray keeps your device ID and links.
