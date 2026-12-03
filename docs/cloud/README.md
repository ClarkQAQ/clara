# Clara Cloud

Clara runs a conversation Agent and one personal Agent per account in a single Go service. The personal Agent can create, follow up on, and manage conversations on the same account. Application data uses Ent with local SQLite by default. Account workspaces use content-addressed blob storage.

## Local setup

Install Go 1.27.4, Bun, and the Protocol Buffers compiler `protoc`. Run the commands from the repository root.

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

To connect an upstream model, sign in as an administrator, create a channel in **Administration → Model channels**, then create a model in **Administration → Models** and add the channel as a candidate. For local tests with the deterministic model, start with `go run ./cmd/clara-cloud server --demo`.

When `DATABASE_URL` is empty, the service uses `DATA_ROOT/clara-ent.sqlite3` with WAL enabled. Supply a PostgreSQL URL to use a dedicated database. The database user needs permission to initialize the tables, and only one service process should use a database. Ent initializes the schema and applies compatible incremental changes at startup. The `admin` command connects to an initialized database. Older split databases and automatic legacy data migration are unsupported. Switching backends leaves the existing data and blobs in place.

## Guides

- [Configuration](configuration.md) covers models, storage, integrations, and runtime settings.
- [Conversation and workspace behavior](usage.md) covers both Agents, chat channels, knowledge spaces, and automations.
- [HTTP and Connect APIs](api.md) covers clients and reverse proxies.
- [Development](development.md) covers code generation and verification.
- [Upgrades](upgrades.md) covers backup, deployment, and client compatibility.
