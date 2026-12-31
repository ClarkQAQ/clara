# Clara documentation

Clara is a personal AI agent. Talk through your day with her, turn a conversation into a document, or build a feature together. Start with [Clara Cloud](cloud/README.md) for a personal chat and shared workspace or [Clara Code](code/README.md) for your local repository. Each runs independently.

## Get started

| Task | Guide |
| --- | --- |
| Start a self-hosted workspace | [Docker Compose](cloud/README.md#deploy-with-docker-compose) · [Local build](cloud/README.md#local-setup) |
| Enable conversations after startup | [Connect a model](cloud/README.md#connect-your-first-model) |
| Get to know Clara | [Personal chat](cloud/usage.md#conversation-and-personal-agents) · [Memory](cloud/usage.md#instructions-and-memory) · [Proactive check-ins](cloud/usage.md#heartbeat) |
| Keep talking from your phone | [Link Telegram or WeChat](cloud/usage.md#chat-channels) · [Reach files on your computer](device-agent/README.md) |
| Customize a fork and integrate upstream changes | [Source modules](modules.md) · [Clara Custom skill](../.agents/skills/clara-custom/SKILL.md) |
| Work on a local project | [Install Code](code/installation.md) · [First session](code/README.md#quick-start) |
| Use an editor or an external agent | [Agent Client Protocol](code/acp.md) |
| Use the same Cloud account in both products | [Sign in from Code](code/configuration.md#clara-cloud-models) · [Connect a computer](device-agent/README.md) |

## Work with Clara

| Workflow | Cloud | Code |
| --- | --- | --- |
| Plan and review a change | [Review a proposal](cloud/usage.md#plan-mode) | [Approve, revise or resume](code/usage.md#agent-and-plan-modes) |
| Provide files and project instructions | [Library and memory](cloud/usage.md#files-memory-and-connected-devices) | [Rules and skills](code/configuration.md#rules-and-skills) |
| Follow up on earlier work | [Conversations and personal agents](cloud/usage.md#conversation-and-personal-agents) | [Sessions and input history](code/usage.md#sessions-and-input-history) |
| Select a model or change reasoning | [Runtime modes](cloud/usage.md#runtime-modes) | [Model selection](code/usage.md#model-and-reasoning-selection) |
| Connect tools | [Tool channels](cloud/configuration.md#tool-channels) | [MCP servers](code/configuration.md#mcp-servers) |

For browser workflows, see [page sharing](cloud/usage.md#sharing-and-document-collaboration), [dictation and documents](cloud/usage.md#search-speech-and-documents) and [automations](cloud/usage.md#automations). For the terminal, see [commands and shortcuts](code/usage.md#commands-and-shortcuts), [file operations](code/usage.md#files) and [background commands](code/usage.md#background-commands).

## Operate Cloud

- [Administer the instance](cloud/configuration.md) and [set processing limits](cloud/limits.md).
- [Configure plans and balances](cloud/configuration.md#subscriptions-and-balances) and [optional payments](cloud/payments.md).
- [Choose storage](cloud/configuration.md#blob-storage), [back up and upgrade](cloud/upgrades.md) and [configure a reverse proxy](cloud/api.md#reverse-proxies-and-the-webui).

## Build and integrate

- **Clients** · [HTTP and Connect](cloud/api.md) · [Request examples](api.http) · [Live editing](cloud/collaboration.md) · [Desktop protocol](cloud/api.md#desktop-connections)
- **Runtime** · [Go examples and packages](code/core.md) · [Prompt assembly](code/prompts.md) · [Cloud agents](cloud/agents.md) · [File storage](cloud/storage.md)
- **Development** · [Cloud](cloud/development.md) · [Code](code/development.md) · [Contributing](../CONTRIBUTING.md) · [Changelog](../CHANGELOG.md)
