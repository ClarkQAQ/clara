# Upgrading Clara Cloud

## Switch to the cloud.v1 RPC namespace

Deploy the Cloud binary and WebUI from the same release. Reload open WebUI tabs and update installed PWAs to pick up the new bindings.

External Connect clients regenerate from `proto/cloud/v1/` and continue using `/api/rpc` as the base URL. Explicit procedure URLs and reverse-proxy route rules use `/api/rpc/cloud.v1.<Service>/<Method>`. For example, forward speech streaming on `/api/rpc/cloud.v1.CloudService/StreamMessageSpeech`. Clients that deserialize structured errors use `cloud.v1.ErrorDetail`. Old `/api/rpc/clara.v1.*` procedure URLs return 404.

## Migrate standalone attachment messages in a development database

Before deploying the new version, run `go run ./cmd/clara-cloud migrate-message-attachments --dry-run` to inspect existing messages. Stop the development service and back up the database, then run `go run ./cmd/clara-cloud migrate-message-attachments --apply` with the same `.env`. The migration preserves original message references and file paths and reassigns timeline sequence numbers. Refresh open pages after restarting the service.

## Upgrade deployments that configured a model through environment variables

Before upgrading, create a channel in **Administration → Model channels** using the previous `MODEL_ENDPOINT`, `MODEL_API_KEY`, and `MODEL_PROTOCOL` values. In **Administration → Models**, use the previous `MODEL` value as both the model API ID and the candidate's upstream model name to preserve existing conversation and client references. Enable the model for the app and API where needed. If a model with that ID is already managed, check its channel and availability settings. Remove the old variables from the deployment environment after moving the configuration. The Agent's default is the first app-enabled model by model API ID.

## Upgrade to the shared API prefix

Backend endpoints use the `/api` prefix. Old endpoint URLs return 404. Upgrade the frontend and Go service together and update external callers' configuration.

- Use `https://clara.example.com/api/rpc` as the Connect client's base URL.
- Use `https://clara.example.com/api/v1` as the base URL for OpenAI-compatible clients, including WebSocket clients using the Responses endpoint.
- Register `https://clara.example.com/api/oidc/<name>/callback` with the OIDC provider and start sign-in at `/api/oidc/<name>/start`.
- Update automation senders to use `/api/automations/<rule-id>/inbox`. Copy the webhook address again from the rule details.
- Request new relay upload URLs, download tickets, and log export tickets issued before the upgrade.

## Account SSH keys

When upgrading from a deployment-level SSH key, existing connections show that a key is required. Install the account public key on each host, select it in each connection, and test the connection. After migration, remove the old deployment public key from each target's authorized keys and remove `SECRETS_SSH_PRIVATE_KEY` from the environment.

## Chat integrations and message identifiers

When upgrading from the HTTP-based Telegram integration, let the old instance finish processing its queued updates, then stop it before starting the new instance with the MTProto credentials. The first MTProto connection starts from Telegram's current update state. Shared-bot bindings carry over for the same bot ID. Older manual Telegram bindings require pairing again. Enterprise WeChat routes are retired on startup and their chat history remains readable.

During the short ID upgrade, stop older instances before starting the new version. New records receive short IDs, and existing stored IDs and links continue to work.

See [storage configuration](configuration.md#blob-storage) for S3 environment-variable changes and [team knowledge spaces](usage.md#team-knowledge-spaces) for Wiki migrations.
