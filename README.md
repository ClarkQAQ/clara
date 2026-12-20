# Clara

<img src="docs/images/clara-logo.png" alt="Clara logo with the pink-haired mascot" width="300">

Clara Cloud provides a self-hosted workspace for conversations and personal Agents. Clara Code brings coding assistance to the terminal. Both share Go packages for model providers, Agent execution, and tools.

## Clara Cloud

Run conversation and personal Agents in a web workspace with files, collaborative pages, and automations. Clara Cloud runs as a single Go service and uses SQLite by default.

[Set up Cloud](docs/cloud/README.md) · [Configure a deployment](docs/cloud/configuration.md) · [Use Cloud](docs/cloud/usage.md) · [API](docs/cloud/api.md)

After setup, run Cloud with the demo model and open `http://127.0.0.1:8080`.

```sh
go run ./cmd/clara-cloud server --demo
```

![Clara Cloud showing a conversation plan and the approval controls](docs/cloud/images/demo.png)

## Clara Device Agent

Connect a computer to Cloud from its system tray or menu bar. Choose **Authorize**, enter the Cloud address and approve the device in the browser. The Cloud Agent can then work with files and run commands on that computer.

```sh
sh scripts/build-device-agent.sh
```

[Run and manage Device Agent](docs/device-agent/README.md) · [Device protocol](docs/cloud/api.md#desktop-connections)

## Clara Code

Explore a codebase, plan changes, and work on a local project while keeping the conversation in your terminal's native scrollback. Clara Code also runs as an ACP Agent for editor clients.

```sh
go run ./cmd/clara-code --demo
go run ./cmd/clara-code --cwd /path/to/project
```

[Install Code](docs/code/installation.md) · [Use Code](docs/code/usage.md) · [Configure Code](docs/code/configuration.md) · [ACP integration](docs/code/acp.md)

![Clara Code showing a conversation and tool output in the terminal](docs/code/images/demo.png)

## Development

The service, CLI and tray entry points live in `cmd/clara-cloud`, `cmd/clara-code` and `cmd/device-agent`. Application packages live under `internal`, grouped by responsibility. The shared Go packages live under `pkg`, and the React application lives in `web`.

[Cloud development](docs/cloud/development.md) · [Code development](docs/code/development.md) · [Shared Go packages](docs/code/core.md) · [Repository guidelines](AGENTS.md)
