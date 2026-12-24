# Clara Cloud

Clara runs a conversation Agent and one personal Agent per account in a single Go service. The personal Agent can create, follow up on, and manage conversations on the same account. Application data uses Ent with local SQLite by default. Account workspaces use content-addressed blob storage.

## Container images

The [GitHub workflow](../../.github/workflows/release.yml) publishes `ghcr.io/clarkqaq/clara-cloud` and [Forgejo](../../.forgejo/README.md) publishes `forgejo.gulugulu.moe/gulugulu/clara-cloud`. Both images target `linux/amd64` and include the WebUI. Use `latest` for the current `master` build or pin the version tag matching a Clara Code release. Mount persistent storage at `/data` and supply the [server configuration](configuration.md) at runtime.

## Local setup

Install Go at or above the version in [go.mod](../../go.mod), Bun and Node.js for Vite. Bun installs the pinned Buf CLI with the frontend dependencies. Run the commands from the repository root.

```sh
sh scripts/verify-go-modules.sh
(cd web && bun install --frozen-lockfile && bun run build)
cp .env.example .env
go run ./cmd/clara-cloud keygen
```

Copy both keys printed by `keygen` into the local `.env` and set `BILLING_CURRENCY` to the deployment's three-letter ledger currency. The service checks `SECRETS_CONFIG_KEY` before opening the database.

```sh
go run ./cmd/clara-cloud server
```

The service listens on `http://127.0.0.1:8080` by default. A new database allows password registration. The first account successfully created, including through a configured OIDC provider, becomes an administrator. Disable password registration in **Administration → Runtime settings**. Use `go run ./cmd/clara-cloud admin admin@example.test` to promote a registered account. Repeating the command is safe, and it returns an error if the address has no account.

After building the WebUI, run `go build -o clara-cloud ./cmd/clara-cloud` to produce a binary with embedded web assets. Keep the data directory on persistent storage and use one service process per directory.

To connect an upstream model, sign in as an administrator, create a channel in **Administration → Channel management**, then create a model in **Administration → Model management** and add the channel as a candidate. For local tests with the deterministic model, start with `go run ./cmd/clara-cloud server --demo`.

When `DATABASE_URL` is empty, the service uses `DATA_ROOT/db.sqlite3` with WAL enabled. Supply a PostgreSQL URL to use a dedicated database. The database user needs permission to initialize the tables, and only one service process should use a database. Ent creates the [file storage schema](storage.md) on startup. This release requires a fresh database. Follow the [upgrade instructions](upgrades.md) to import selected administration data. The `admin` command connects to an initialized database. Older split databases and automatic legacy data migration are unsupported. Switching backends leaves the existing data and blobs in place.

## Runtime modes

When you send a message, a divider above it shows any change in model or reasoning effort since your previous message. The first message establishes the initial selection. Adjusting the picker or switching back before sending adds no divider. If both values change, each gets its own divider. These entries stay in the timeline and take up no model context.

Open the model picker in an ordinary conversation. The last slider position selects Ultra. Throughout the task, the Agent checks whether parallel work would save time or improve quality. It can delegate even one independent task while continuing the main work. It handles simple or strictly sequential tasks directly.

Select ∞ or drag past the last slider position and hold for one second to enable Persistent. Persistent keeps Ultra's parallel delegation and adds independent checks and continued execution. If a check finds gaps, the Agent can send fixes back to the original workers and verify the integrated result again. Moving the slider back selects an ordinary reasoning level.

Both modes are visible by default. In **Settings → Personalization → Composer**, hide either mode independently. If the selected mode is hidden, subsequent messages use the previous ordinary reasoning level or the model default. Running and queued turns keep their original selection.

Cloud keeps working when the browser disconnects. Timed waits and verification progress are part of the run checkpoint. Expand the execution timeline to review agent messages, tool activity and results. Plan mode still requires approval. The personal Agent can choose a runtime for an ordinary conversation through `manage_conversations`.

Select a subagent name or an activity entry to open its read-only conversation in a dialog. Each round shows the assignment, messages, expandable tool activity and reply. File changes cover successful `write` and `edit` operations recorded for that subagent. The conversation stays open behind the dialog. Older sessions show the activity they captured.

## Maintaining translations

Use stable, dot-separated tags such as `library.selection.count` and `mail.emailChange.code.body`. Keep the [WebUI catalogs](../../web/src/shared/i18n/messages) and [outbound message catalogs](../../internal/i18n) independent. Each translation of a tag must use the same named placeholders. Keep error reasons, stored identifiers and user content separate from translated labels.

In the WebUI, add a Simplified Chinese and English pair to the owning feature. Register new groups in [catalog.ts](../../web/src/shared/i18n/catalog.ts). Call `t(tag, values)` when rendering, or `rich(tag, values)` for React elements. Use `{count}` and English `one` and `other` forms for quantities. In Go, declare a tag and add both templates, then select the catalog using the recipient's language at delivery time.

Run `(cd web && bun run check:i18n)` and `go test ./internal/i18n` to check the catalogs. The Web build also checks tag references and parameters with TypeScript. Verify both languages on desktop and mobile, including live switching with a draft open and an offline reload.

## Guides

- [Configuration](configuration.md) covers models, storage, integrations, and runtime settings.
- [Conversation and workspace behavior](usage.md) covers both Agents, chat channels, library sharing and pages, and automations.
- [HTTP and Connect APIs](api.md) covers clients and reverse proxies.
- [File storage](storage.md) covers tables, document recognition, image metadata and archives.
- [Collaboration](collaboration.md) covers editing, presence and concurrent updates.
- [Development](development.md) covers code generation and verification.
- [Upgrades](upgrades.md) covers backup, deployment, and client compatibility.
