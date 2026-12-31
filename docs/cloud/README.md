# Run Clara Cloud

Clara Cloud gives Clara a place to keep in touch and work with you. In a [personal chat](usage.md#conversation-and-personal-agents), she can remember your preferences, follow up on a conversation and coordinate work across projects. You can also open a separate chat to analyze a file or edit a page with teammates.

One Go process serves the web app, files and background jobs. Start with [Docker Compose](#deploy-with-docker-compose) or [build from source](#local-setup). You can connect a model and enable personal chat after the service is running.

Cloud can also run [Podkit workspaces](containers.md) on the built-in node or on individually configured remote nodes. All subscription tiers start with zero containers.

## Deploy with Docker Compose

Use Docker with the Compose plugin on a machine that runs `linux/amd64` containers. The [GitHub image](https://github.com/ClarkQAQ/clara/pkgs/container/clara-cloud) includes the web app. An ARM host needs x86-64 emulation to run this image.

1. Save [compose.yaml](../../compose.yaml) in an empty directory and open a terminal there. On GitHub, open the file and select **Download raw file**. If you already have a checkout, you can also run Compose from the repository root.

2. Choose a ledger currency **before you start**. The example uses `CNY`. For another currency or a different host port, put the relevant lines in a `.env` file next to `compose.yaml`. This example uses US dollars and port 8090.

   ```dotenv
   BILLING_CURRENCY=USD
   CLARA_PORT=8090
   ```

   The first start records the currency in the database. Changing the setting later prevents startup. Restore the original value to reopen the same database.

3. Start the service and check its status.

   ```sh
   docker compose up -d
   docker compose ps
   ```

4. Visit [localhost:8080](http://localhost:8080) or use the host and port you chose. You should see the sign-in page. For a command-line check, run `curl -I http://localhost:8080/api/health`. A ready server returns `204` and `X-Clara-Status: ok`. If startup fails, inspect `docker compose logs cloud`.

The volume named `data` in Compose holds the SQLite database, local files and service keys. On first start the container runs `clara-cloud keygen` and saves the result as `/data/.env`. Subsequent starts reuse those keys. The optional host `.env` above supplies Compose variables and stays outside the volume.

Use `docker compose down` to stop and remove the containers. Run `docker compose up -d` from the same project directory to reuse the volume. **Removing the volume also removes the database, files and keys.** Read the [backup and upgrade guide](upgrades.md) before replacing an existing release.

### Container images

The [GitHub workflow](../../.github/workflows/release.yml) publishes `ghcr.io/clarkqaq/clara-cloud`. [Forgejo](../../.forgejo/README.md) publishes `forgejo.gulugulu.moe/gulugulu/clara-cloud`. Both include the same web app for `linux/amd64`. The [independent node](containers.md#connect-an-independent-node) is available from both registries as a separate `clara-container` image for the same platform. The Compose example uses `latest` from `master`. To pin a build, replace `latest` with the version tag of the corresponding Clara Code release.

## Connect your first model

Cloud can run without a model. The first account created on a fresh instance becomes the administrator, including when created through an identity provider. Sign in with that account and open **Administration** from the account menu.

1. In **Model channels**, choose **New model channel**. For an API key channel, enter the provider's API URL and credentials and select the supported protocols. For a [Codex subscription](configuration.md#codex-oauth-channels), authorize the account in Cloud. Add an upstream model ID by hand or select one from the provider's catalog. Save the channel.
2. In **Manage models**, choose **New model**. Give it a model API ID, select **Add candidate**, and choose the channel and upstream model. Enable **Available in the app** and save.
3. Open **New chat**, choose the model and send a short question. If the model has a price, the account needs an allowance or balance to cover the request.

A channel describes how to reach a provider. A managed model is the choice users see. You can change providers or add fallback candidates in the web app without changing the deployment.

| If you see this | Check here |
| --- | --- |
| The model is missing from the picker | Confirm in-app access, a working upstream candidate and the account's [tier permissions](configuration.md#subscriptions-and-balances). |
| The first request fails | Check **Request logs** for the attempted channel, protocol, model ID and billing result. |
| File uploads, the personal agent or automations are unavailable | Grant the corresponding rights on an active or default tier in **Subscriptions**. A fresh database has no default tier. |

To change who can register, open **Administration → System → Runtime settings**. To promote another registered account in a Compose deployment, run `docker compose exec cloud clara-cloud admin user@example.com`. Repeating the command keeps the account's role. An unknown address returns an error.

## Start a personal chat

1. In **Administration → Billing → Subscriptions**, [configure a tier](configuration.md#give-accounts-access) and enable **Personal Agent and automations**. Grant storage for files and long-term memories. Assign the tier to the account or choose it as the default for accounts without a subscription.
2. Open **Clara** in the sidebar. Try *“I'm giving my first demo tomorrow. Can we practice the opening together?”* Later, ask her to turn your rehearsal notes into a one-page brief.
3. [Connect Telegram or WeChat](usage.md#chat-channels) to continue the conversation elsewhere. Clara can [check in on her own](usage.md#heartbeat). For a specific time, use a [scheduled automation](usage.md#automations).

## Local setup

Cloud and the [independent container service](containers.md#connect-an-independent-node) use the [Podkit](https://github.com/ClarkQAQ/podkit) module pinned in [go.mod](../../go.mod).

Install the Go version required by [go.mod](../../go.mod) or newer, Bun and Node.js. From the repository root, prepare the dependencies and the embedded web app.

```sh
sh scripts/verify-go-modules.sh
(cd web && bun install --frozen-lockfile && bun run build)
go build -o clara-cloud ./cmd/clara-cloud
```

For a **new** installation, initialize the two service keys and set a three-letter ledger currency. If you already have a `.env`, keep its keys and settings. See [the environment reference](../../.env.example) for the optional fields.

```sh
./clara-cloud keygen > .env
echo 'BILLING_CURRENCY=CNY' >> .env
./clara-cloud server
```

Open [localhost:8080](http://localhost:8080) and [configure a model](#connect-your-first-model). To run directly from the checkout after building the web app, use `go run ./cmd/clara-cloud server`. The [development guide](development.md) covers the deterministic test model, Vite and verification.

By default the service uses `./data/db.sqlite3` with write-ahead logging and local blob storage. Set `DATA_ROOT` to move the data directory or `DATABASE_URL` to use a dedicated PostgreSQL database. Give the database user permission to create tables. Use one server process per database and data directory. Switching backends leaves existing data in place. For older split databases or file layouts, follow the [migration instructions](upgrades.md).

## Where to go next

| Task | Guide |
| --- | --- |
| Work with conversations, files, pages and scheduled tasks | [Use Cloud](usage.md) · [Runtime modes](usage.md#runtime-modes) · [Agent behavior](agents.md) |
| Connect a computer to your workspace | [Local devices](../device-agent/README.md) |
| Configure authentication, models, subscriptions and tools | [Administration](configuration.md) · [Processing limits](limits.md) · [Payments](payments.md) |
| Configure a proxy or build an API client | [HTTP and Connect APIs](api.md) |
| Understand file storage and simultaneous edits | [Storage](storage.md) · [Collaboration](collaboration.md) |
| Maintain an installation or build a release | [Upgrades](upgrades.md) · [Development](development.md) · [Forgejo publishing](../../.forgejo/README.md) |
