# Develop Clara Code

Start at [the CLI entry point](../../cmd/clara-code) and follow the layer you need to change. The terminal and ACP host share the runtime and local session store.

| Responsibility | Source |
| --- | --- |
| Parse commands and start a host | [CLI](../../internal/cli) · [Coding host](../../internal/coding) |
| Render input and output, load settings | [Terminal](../../internal/terminal) · [Settings](../../internal/setting) |
| Store and resume conversations | [Code store](../../internal/store/code) · [Ent schema](../../ent/code/schema) |
| Connect a device and exchange messages | [Device agent](../../internal/deviceagent) · [Wire types](../../pkg/appwire) |
| Reuse the agent loop, providers and tools | [Go packages](core.md) · [Prompt lifecycle](prompts.md) · [Examples](../../examples) |

## Build and verify

Use a toolchain compatible with [go.mod](../../go.mod). Run from the repository root.

```sh
sh scripts/verify-go-modules.sh
go build -o clara-code ./cmd/clara-code
./clara-code --demo
```

For CLI and shared Go changes run `sh scripts/check-code.sh`. It covers unit and race tests, vet, lint and builds for the CLI and examples. See the [repository guidelines](../../AGENTS.md) for targeted checks. Example hosts use the separate `CLARA_CORE_*` settings.

- **Terminal changes.** Run the platform PTY or tmux tests for resize, cursor placement, paste, attachments, rewind and native scrollback. Check IME composition and real clipboard behavior in VS Code and a native terminal. The automated clipboard checks use mock adapters and a private named macOS pasteboard.
- **Session changes.** Use a temporary `CLARA_CODE_HOME`. The database is `sessions.sqlite3`. Edit the schema, then use `go generate ./ent` to regenerate the independent Code and Cloud clients.
- **Cloud changes.** Test sign-in across CLI, terminal, ACP and the foreground connector with `go test ./internal/setting ./internal/coding ./internal/cli ./internal/server -run 'Cloud|Desktop'`.

## Cloud integration

The device agent owns authorization, shared credentials in `cloud/state.json` and the login and connector locks. Only `clara-code device` opens the reverse WebSocket. Settings resolve the virtual catalog through `GET /api/desktop/models`. The Responses adapter posts to `/api/desktop/responses`. Files, commands, attachments, compaction and session state stay on the Code host. [Connection protocol](../cloud/api.md#clara-code-sign-in)

## Publishing

A push to `master` or a manual run on that branch starts **Publish Clara Code and Cloud**. Re-run the original jobs to retry a commit. Full Git history supplies the version `r<commit count>.g<12-character commit hash>`. To set a local build's reported version use `go build -o clara-code -ldflags '-X main.version=VERSION' ./cmd/clara-code`.

[GitHub](../../.github/workflows/release.yml) builds six archives in parallel. [Forgejo](../../.forgejo/README.md) builds them on one runner. Both use [build-code.sh](../../scripts/release/build-code.sh) and publish `SHA256SUMS`. The [icon](images/clara-code-icon.png) and [wordmark](images/clara-code-wordmark.png) are in this guide's image directory.
