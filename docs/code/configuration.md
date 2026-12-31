# Configure Clara Code

Use `/config` to change saved preferences. Use `/status` to see the active settings and `/model` to try a different selection. See the [example JSON files](../../cmd/clara-code/example) for a complete setup.

## First launch

Choose **Sign in with Clara Cloud** to load your account's [available models](#clara-cloud-models). For a direct connection, choose **Configure a model provider**. Select an existing provider or enter its ID, protocol, base URL and optional API key. Choose **Fetch models** or **Enter model ID**. Expand **Model parameters** to set the context window and maximum output in tokens.

Use ↑/↓ to move, Enter to confirm and Esc to go back. The first model becomes the default. If you select several, choose one default before saving. The last step saves the provider and its models together and opens the conversation. Existing interface preferences stay in place. Demo, resume and ACP sessions skip this menu.

## Manage providers and models

Run these commands from a shell without starting a conversation. In an interactive terminal, `clara-code provider` opens the same form as [`/provider`](usage.md#manage-direct-providers). A provider can be saved before it has any models.

```sh
clara-code provider add gateway --base-url https://gateway.example/v1 --protocol responses
clara-code model add --provider gateway coding fast --default coding
clara-code provider list
clara-code provider show gateway
clara-code model list --provider gateway
clara-code model show --provider gateway coding
clara-code provider edit gateway --name "Work gateway" --protocol completions
clara-code model edit --provider gateway coding --id org/model-v2 --name "Coding" --context-window 128000 --max-output-tokens 8192
```

An alias belongs to one provider. Use `--id` to map a single alias to an upstream ID. A batch uses each ID as its alias. The first batch needs `--default ALIAS` in a script. Later additions keep the saved default, active session and reasoning settings. Specify `--provider ID` when the provider is ambiguous. Missing required values in a script return an error.

`clara-code model fetch --provider gateway` queries `GET <base_url>/models` with the provider's headers, authentication and [request timeout](#requests-and-retries). It reads `data[].id` and follows `has_more` pages using `last_id` or the last listed ID as `after`. The picker marks repeated IDs and labels configured aliases and their upstream IDs. Only new IDs can be selected. Redirect or pipe the output to get candidate IDs, one per line, without changing the catalog. Pass the desired IDs to `model add`.

Commands operate on the global files unless you pass `--project`. Use `--cwd DIR` to select the working directory. Project reads include global entries. Editing an inherited entry writes only the changed fields. Removing a project override restores the global entry. Global keys go in `auth.json`. A project inherits the global key unless you set an explicit `api_key` in the project's `models.json`. Use the hidden key field or the standalone provider option `--api-key KEY`.

```sh
clara-code model edit coding --provider gateway --project --id org/project-model
clara-code model remove coding --provider gateway --project
clara-code model remove fast --provider gateway --replace coding
clara-code provider remove gateway --replace-provider backup --replace alternate
```

To remove an entry directly, omit the replacement. Interactive removal asks for a choice unless you supply a replacement or `--yes`. Only affected defaults change. A removed model stays visible in past conversations. When its mapping is unavailable, choose a model before sending another message. Removing the last model enables setup again. Cloud entries are read-only in Code. Manage them in the Cloud WebUI.

## Edit saved preferences

Open `/config` in a conversation. Press Tab to switch between **Global** and **Project**. The picker keeps the same field selected. Use ↑/↓ to choose a setting, Enter to edit and Enter again to save. Switching tabs discards an unconfirmed choice. Esc goes back or closes the picker.

- **Global** edits `~/.clara/settings.json`. Select **Default** to restore the built-in value shown in parentheses.
- **Project** edits `.clara/settings.json` in the conversation's working directory. Select **Inherit** to use the global value shown in parentheses, or the built-in value when the global key is absent. Only the Global tab appears when both scopes share a directory.

The picker covers prompt suggestions, Plan startup and approval behavior, runtime mode, terminal color, Markdown, animation, tooltips, ACP step expansion and transcript page length. **Transcript page lines** applies the next time you open **Ctrl+O**. Other changes apply on the next launch.

Clara validates edits against the saved files before writing. It preserves concurrent manual changes and reports conflicts. Use [`-c`](#command-line-overrides) for temporary overrides.

## Configuration files and precedence

Clara Code uses `~/.clara/` on every platform. Set `CLARA_CODE_HOME` to select a different global data directory. Files are optional JSON objects.

| File | Contents |
| --- | --- |
| [settings.json](../../cmd/clara-code/example/settings.json) | Default model, reasoning, runtime mode, compaction, theme, terminal preferences, images and external ACP roles |
| [models.json](../../cmd/clara-code/example/models.json) | Local services under `providers` and their model catalogs |
| [auth.json](../../cmd/clara-code/example/auth.json) | Local API keys under `providers` or `channels`. Global only. |
| `cloud.json` | Shared Cloud sign-in with `device_id`, `instance`, `account_id` and `token`. Logout retains `device_id` and the editable `instance` for the next login. Global only. |
| [tools.json](../../cmd/clara-code/example/tools.json) | Local tool preferences, [channels](channels.md) and tool deadlines |
| [mcp.json](../../cmd/clara-code/example/mcp.json) | MCP servers by name |
| [keybindings.json](../../cmd/clara-code/example/keybindings.json) | Terminal shortcuts by context |
| `cloud/models-store.json`, `cloud/tools-store.json` | Generated Cloud catalogs scoped to the signed-in account and instance |

Clara resolves `--cwd` first. Later sources take precedence over earlier ones.

1. Built-in defaults.
2. Global JSON files.
3. Project JSON files in `.clara/` directly inside the selected working directory. Project `auth.json` and `cloud.json` files and configuration in ancestor `.clara/` directories are ignored. A directory that also serves as the global data directory is loaded once.
4. `CLARA_CODE_*` environment overrides.
5. Repeated `-c/--config key=value` overrides in argument order.
6. Dedicated `-m/--model` selection.

Launching in `web/` uses `web/.clara/` as the only project configuration. [Instruction files](#rules-and-skills) have their own discovery order. Resume loads the saved working directory's configuration and reapplies launch overrides. No repository detection is involved. To switch from an older setup, copy the settings you want into the new files. Code only reads the JSON layout.

## Model providers

Select a provider and its model alias in `settings.json`.

```json
{
  "model_provider": "gateway",
  "model": "coding",
  "model_reasoning_effort": "high",
  "plan_mode_reasoning_effort": "high",
  "default_plan_mode": true,
  "disable_plan_mode_on_approval": true
}
```

Define the service in `models.json`. Replace the example URL and capabilities with those supported by your endpoint.

```json
{
  "providers": {
    "gateway": {
      "name": "Gateway",
      "base_url": "https://gateway.example/v1",
      "wire_api": "responses",
      "request_max_retries": 3,
      "request_timeout_ms": 600000,
      "stream_idle_timeout_ms": 120000,
      "models": {
        "coding": {
          "all_requests_prompt": "Keep technical identifiers in their original spelling.",
          "agent_prompt": "Include file paths when describing edits.",
          "context_window": 1048576,
          "input_modalities": ["text", "image"],
          "default_reasoning_level": "high",
          "supported_reasoning_levels": ["low", "high", "max"]
        }
      }
    }
  }
}
```

Add the matching entry in the global `auth.json`.

```json
{"providers": {"gateway": {"api_key": "REPLACE_ME"}}}
```

### Model prompts

Set either or both fields on a model in `models.json`. Each provider and alias has its own prompts, even when two aliases share an upstream `id`.

- `all_requests_prompt` applies to every language model request, including compaction summaries.
- `agent_prompt` applies to Agent, Plan and Clara subagents, including reviewers. Each subagent uses its selected model. Next-message suggestions reuse the original request prefix, including both prompts.

Project configuration can override either field independently. Set a field to `""` to clear an inherited prompt. Clara skips whitespace-only values. Open `/model` to refresh the local catalog. Switching to another configured model changes the [request prefix](prompts.md#request-composition) on the next turn.

### Requests and retries

- Set `wire_api` to `responses` or `completions`. Set `api_key` or override it with `CLARA_CODE_API_KEY`. Providers can also supply literal or environment-backed headers.
- Set `request_timeout_ms` on a direct provider in `models.json` to control connection setup, TLS, upload stalls and the wait for the first model output. The default is 600,000 ms. Upload progress restarts the wait, and the full interval starts again when the request has been sent.
- Set `stream_idle_timeout_ms` to limit gaps between outputs. Omit it to use the provider's wait. Text, reasoning, tool arguments and audio count as output for JSON and streaming responses. Headers, heartbeats and empty events leave the timer unchanged. Total generation can run longer than either interval.
- A model with both fields omitted inherits the provider's pair. A model with only `request_timeout_ms` set uses that value for both phases. An explicit idle value overrides only the idle phase. An explicit zero disables the corresponding timer. A timeout ends the current attempt. Code uses the Cloud route's effective settings for Cloud models.
- `request_max_retries` covers eligible connection and stream failures, including unexpected EOF, per model step. The default is three retries after 5, 10 and 20 seconds. A valid provider delay can override the wait. Zero disables retries.
- For DeepSeek Responses models, Code sends the saved `reasoning_text` with the tool call even when it also has an encrypted reference. If an upstream explicitly asks for missing reasoning, Code retries the model step with the saved text and tool results. This uses the same retry budget and leaves completed tools untouched. A generic HTTP 400 does not trigger this recovery.
- Add an API `id` when the catalog name differs from the upstream ID. Entries also support names, descriptions, priority, visibility, context and output budgets, modalities, reasoning, summaries, verbosity and parallel tool calls. With no modalities listed, Clara allows text and images.
- For Responses, explicit effort applies to configured aliases too. Use `"default_reasoning_summary": "none"` to omit `reasoning.summary`. The wire accepts `auto`, `concise` and `detailed`.

The model's wait also covers an HTTP or HTTPS proxy tunnel. Active requests have no separate global HTTP deadline. See [Cloud processing limits](../cloud/limits.md) for provider and managed-model settings.

### Image input

For direct providers, configure `images` in `settings.json`. Code uses these settings for pasted files, ACP submissions and the local `view` tool.

| Key | Scope and behavior |
| --- | --- |
| `max_source_bytes` | Reject a larger source file before decoding. Defaults to 16 MiB. |
| `max_decode_pixels` | Reject a source whose width times height exceeds this count. Omit to use the larger of 64 million pixels and `max_pixels`. |
| `max_pixels`, `max_dimension` | Resize the model copy to fit the pixel count and longest side. Defaults to 64 million pixels and 2,048 pixels. |
| `max_attachments`, `max_total_bytes` | Limit images and combined normalized bytes per submission. Omit, use zero or use `-1` to disable either limit. |

A Cloud model's [catalog entry](../cloud/api.md#models) supplies its file, pixel, dimension, count and request-size budgets. Selecting another model or refreshing the catalog updates these budgets. Code includes base64 image data and tool results when checking history against the model's request budget. A local provider with no byte budget relies on its context window and ordinary compaction policy.

### Session or user default

Choose **Current session only** in [`/model`](usage.md#model-and-reasoning-selection) when a project supplies the provider or changes its mapping. A user default must resolve to the same provider and model using the global files alone.

**Set as user default** updates only the selected fields in `settings.json`. Clara rereads the file before writing. It preserves manual edits and deletions made since loading, saves independent changes and reports conflicting fields. Project, environment and CLI overrides still apply to new sessions. Existing sessions retain their selections.

| Key | Effect |
| --- | --- |
| `model_provider`, `model` | Select the source and catalog entry. |
| `model_reasoning_effort` | Pick an advertised Agent level. Explicitly unsupported levels fail. |
| `plan_mode_reasoning_effort` | Set Plan separately or leave empty to inherit Agent effort. |
| `runtime_mode` | Choose `"swarm"` or `"persistent"` for both Agent and Plan. Use `""` to apply the saved ordinary levels. See [runtime modes](usage.md#runtime-modes). |

Swarm and Persistent select the highest level in `supported_reasoning_levels` for the main agent only. The main agent chooses reasoning levels for [local subagents](usage.md#delegated-tasks) by assignment. Clara ranks standard levels from `none` through `minimal`, `low`, `medium`, `high`, `xhigh` and `max`. If the list includes custom levels, list all levels from lowest to highest. With an empty or omitted list, these modes leave the main agent's effort to the provider.

Two other top-level settings control the workflow. `default_plan_mode` starts new sessions in Plan by default. `disable_plan_mode_on_approval` switches subsequent messages to Agent after approval by default. Set it to `false` to keep planning follow-ups. Approved work always executes in Agent mode.

## Clara Cloud models

Use [Cloud sign-in](usage.md#using-clara-cloud) to obtain a catalog. A saved default can look like this when your account has the alias `coding`.

```json
{
  "model_provider": "clara-cloud",
  "model": "coding",
  "model_reasoning_effort": "high",
  "plan_mode_reasoning_effort": "",
  "runtime_mode": ""
}
```

Code keeps the login in `cloud.json` and the generated catalog in `cloud/models-store.json`. Cloud locks and generated catalogs share the `cloud/` directory. Signing out retains the installation ID and instance. The virtual provider uses `clara-cloud`, prepending `@` until the name is unique if a local provider already owns it. Use the full alias and provider ID shown by `/model`.

The catalog includes models enabled for in-app access under the same tier and billing rules as the WebUI. It supplies modalities, token budgets, reasoning levels and both [model prompts](#model-prompts) set by the Cloud administrator. Local `models.json` entries apply only to direct providers. Code refreshes the catalog at login, on opening a Cloud conversation and in `/model`. One turn reuses its catalog.

Switching instances looks up the saved alias on the new server. Choose another model if it is missing. Unsupported effort falls back to the model default with a notice and leaves the user file intact. Choose **Inherit Agent** to restore shared effort after a Plan fallback.

## Environment variables

For a single shell session, substitute your provider's values.

```sh
export CLARA_CODE_ENDPOINT='https://gateway.example/v1'
export CLARA_CODE_PROTOCOL='responses' # or completions
export CLARA_CODE_MODEL='your-model'
export CLARA_CODE_API_KEY='your-key'
clara-code
```

`CLARA_CODE_MODEL_PROVIDER` chooses the provider. Endpoint, protocol and key overrides apply to the provider selected at this layer. `CLARA_CODE_MODEL_REASONING_EFFORT` takes precedence over `CLARA_CODE_EFFORT`. Use `CLARA_CODE_PLAN_MODE_REASONING_EFFORT` for Plan. The three [compaction settings](#context-window-and-compaction) also accept `CLARA_CODE_COMPACTION_RESERVE_TOKENS`, `CLARA_CODE_COMPACTION_BACKGROUND_TOKENS` and `CLARA_CODE_COMPACTION_KEEP_RECENT_TOKENS`. The [Go examples](core.md) use `CLARA_CORE_*`.

## Command-line overrides

```sh
clara-code --cwd /path/to/project \
  -c 'model_provider="gateway"' \
  -c 'plan_mode_reasoning_effort="max"' \
  -c 'tui.status_line=["model","context","directory"]'
clara-code -c 'model_providers."my.gateway"={base_url="http://localhost:8080/v1",wire_api="completions"}'
```

Each `-c` splits at the first `=`. Values parse as TOML with a string fallback. Dotted and quoted keys, arrays and inline tables work. Tables merge by key and arrays replace the previous array. Errors identify the source and path while masking secrets.

## Terminal UI

Configure `tui` in `settings.json` for color, Markdown, animation, hints and previews. In `keybindings.json`, remap actions for `composer`, `picker`, `question` or `rewind`. Key conflicts within a context stop startup. Text entry, IME and bracketed paste keep their native behavior.

```json
{
  "tui": {
    "prompt_suggestions": true,
    "expand_steps": false,
    "pager_lines": 1000,
    "status_line": ["state", "model", "context", "session_cache_efficiency", "round_cache_efficiency"]
  }
}
```

`prompt_suggestions` defaults to true for the terminal and [ACP editors that opt in](acp.md#prompt-suggestions). Set it to false in the user or project configuration, or run `clara-code -c tui.prompt_suggestions=false` for one launch. This setting remains local when using a Cloud model. Turning off predictions keeps command and shortcut tips available.

Each eligible reply can trigger one background model request. It reuses the main request's model, reasoning effort, instructions, tools and cache key when present. Clara appends the reply and prediction instructions to the same input prefix. The provider determines actual cache hits. High reasoning effort can increase latency and cost. `/status` includes prediction tokens in total usage and reports their cache efficiency separately from the main session and round.

The `expand_steps` preference applies only to compatible ACP clients. In the TUI, [execution steps](terminals.md#single-commands-and-execution-steps) stay visible. Direct calls use up to two wrapped rows for the command and two for its output by default. Positive `tool_output_lines` values override the output length. Zero hides output previews for direct calls and scripts. Errors remain visible. Remap the read-only transcript shortcut **Ctrl+O** with `toggle_steps` in the `composer` section of `keybindings.json`.

Use **Transcript page lines** in `/config` or set `tui.pager_lines` to a positive integer. The default is 1,000 wrapped content rows per **Ctrl+O** page, excluding the footer. The setting controls how much of the snapshot Clara writes to the terminal at once. It does not limit total history. If the terminal drops earlier rows, choose a smaller page size and reopen the viewer. For a single launch, use `clara-code -c tui.pager_lines=500`.

Add `directory` to the list or use `[]` to hide the left fields. The order is the display order.

- **Context** shows the latest measured request or an estimate marked `≈` after compaction. Percentages subtract a 12,000-token baseline. Cumulative usage appears in `/status`.
- **Cache efficiency** divides cached input tokens by all input tokens over the session or the current run, including tool continuations and steering. While idle, the round field shows the last run. Counters survive recovery, model changes and compaction. New sessions and forks start fresh. Incomplete data or no input shows `unknown`. A reported zero shows `0.0%`.

## Account, device and session timeouts

Use the `timeouts` object in `settings.json`. The values are whole seconds. Zero or omission selects the default for that operation. The standalone `login`, `logout` and `device` commands read the user file and accept `-c` overrides independently of project and model configuration. If the file cannot be read as a JSON object, these commands still accept launch overrides and use defaults for the remaining fields. For example, use `clara-code device -c timeouts.http_seconds=90` to change one launch.

| Key under `timeouts` | Default | Scope |
| --- | --- | --- |
| `login_seconds` | 300 | Authorization window in seconds after terminal confirmation, including browser callback or device polling and token exchange. A device code also expires at the deadline returned by Cloud. The earlier deadline ends the attempt. |
| `http_seconds` | 60 | Each ordinary request, including account status, token exchange, logout, catalog refresh, MCP initialization and the foreground device handshake. An established device connection can outlast this interval. |
| `session_write_seconds` | 10 for checkpoints, task events and session database locks, 2 for input history and skill settings | One persistence operation, including final checkpoints after cancellation. SQLite uses a signed 32-bit millisecond busy timeout, so values above 2,147,483 whole seconds fail validation. |
| `clipboard_seconds` | 4 | One system clipboard read. Expiry interrupts the read. |

A positive `session_write_seconds` also sets the time allowed to finish pending writes on close. The main session, local task group and each external ACP agent get separate waits. The shutdown wait defaults to 12 seconds. A normal ACP close uses the tool deadline unless an explicit close deadline applies. An external process can be terminated if its close deadline expires.

Cloud model requests follow the effective Cloud processing limits for the selected model and upstream channel. Account request deadlines apply only to login, logout and discovery.

## Tool deadlines

The table uses CLI paths. In `tools.json`, omit the leading `tools.`. The `tui` section belongs in `settings.json`.

| Setting | What it controls |
| --- | --- |
| `tools.default_timeout_seconds` | One tool execution in whole seconds. The default is 600. Channel overrides can extend or shorten it. |
| `tools.parallel` | Concurrent independent reads |
| `tools.task_concurrency` | Concurrent child tasks. Each wait uses the tool deadline or a shorter requested interval. Children continue when a wait expires. |
| `tools.output_bytes` | Output page size. Use `read` for the rest, even after reopening the session. |
| `tools.shell.buffer_bytes` | Bytes of already-read process output retained after polling. Zero or omission retains 1 MiB. Unread output remains available. |
| `tui.input_bytes` | Local submission size. Rejected drafts remain editable. |

Tool, command, model and connection deadlines accept values beyond 24 hours. The duration must fit in Go's signed 64-bit nanosecond representation. Zero or omission inherits the next applicable tool deadline. A caller can still cancel an operation earlier.

A shell command uses the tool deadline. The `timeout` argument can shorten the wait. [Interactive terminals](usage.md#background-commands) run separately.

Upgrades accept but ignore legacy `tools.timeouts`, `tools.shell.timeout_seconds`, `tools.task_wait_seconds`, `timeouts.cloud_request_seconds`, `timeouts.device_connect_seconds`, MCP `connect_timeout_sec` and speech probe and handshake timers. This applies to user files, project files and launch overrides. Explicit channel and MCP tool overrides stay in effect.

## Web search and fetch

A local search channel uses a separate service. For example, add this object in `tools.json`.

```json
{
  "web_search": {
    "provider": "deepseek",
    "api_key_env": "DEEPSEEK_API_KEY",
    "fetch_enabled": true,
    "query_runes": 1024,
    "results": 50
  }
}
```

Choose `deepseek` with a key environment variable (default endpoint `https://api.deepseek.com`) or `openserp` with the instance `base_url`. Both enable `clara__web__search` for Code and ACP. Set `web_search.request_timeout_seconds` in `tools.json` to override the deadline for both operations. The HTTP request uses the same deadline. Local page fetching requires `fetch_enabled`. With no local search provider, setting only `fetch_enabled` to `false` disables Cloud fetching while keeping Cloud search available. Set `enabled` to `false` to disable the channel. When a local channel is absent, a signed-in session can use a matching Cloud channel. Local validation and execution errors are returned directly. See [tool channels](channels.md).

## MCP servers

Set `enabled` for each server in `mcp.json`. Code supports stdio and HTTP transports, headers, environment variables and per-server execution deadlines. Define external ACP roles under `acp_agents` in `settings.json`.

MCP connection and discovery use `timeouts.http_seconds`. If initialization expires, Code reports the failure and skips an optional server. A required MCP server failure stops startup.

For external ACP roles, `connect_timeout_sec` can override the initialization timeout. Otherwise the tool execution deadline applies. The enclosing list or spawn operation allows a longer explicit initialization window.

A positive `tool_timeout_sec` on a server applies to every call to that server, including calls by subagents. Zero or omission inherits `tools.default_timeout_seconds`. Keep the original server name in `mcp.json` even when its script identifier contains a hash.

Leave `protocol_version` empty for automatic negotiation. To pin a version for a single launch of an existing `auv` server, use `clara-code -c 'mcp_servers.auv.protocol_version="2025-03-26"'`. This starts the handshake with `initialize`. [Diagnose startup](usage.md#mcp-connections)

## Context window and compaction

Clara Code uses the raw model window from the Cloud catalog or the provider model’s `context_window`. If the window is unknown, it estimates 262,144 tokens. The model’s `max_output_tokens` controls generation separately.

```json
{
  "compaction": {
    "reserve_tokens": 16384,
    "background_tokens": 32768,
    "keep_recent_tokens": 20000
  }
}
```

All three settings are nonnegative token counts. The example shows the shared defaults in `settings.json`. To override one setting for the direct model `gateway/coding`, add `"compaction": {"reserve_tokens": 32768}` to that model in `models.json`. Omit a model key to inherit its global value. Cloud aliases inherit the catalog's effective compaction settings unless a local `compaction` key overrides them. Code also accepts launch overrides such as `-c compaction.background_tokens=0`.

| Setting | Effect |
| --- | --- |
| `reserve_tokens` | When estimated input exceeds the window minus this reserve, finish compaction before sending the request. |
| `background_tokens` | Start a background summary this many tokens before the blocking threshold. Set to 0 to disable background summaries. |
| `keep_recent_tokens` | Target for keeping recent messages and complete tool exchanges intact. Active input and tool boundaries can change the exact amount. |

Both thresholds use strict greater-than comparisons and stop at zero. Summary requests use the selected provider’s `request_max_retries` setting, including zero. Background summaries can continue between turns until the conversation closes. With a 128,000-token window and the shared defaults, background work can start above 78,848 tokens. The next request waits for compaction above 111,616 tokens. `/status` and `/context` show the current thresholds. See [context checkpoints and compaction](prompts.md#window-budgets-and-compaction) for request accounting and recovery.

## Rules and skills

Clara reads global `AGENTS.md` from the data directory first. It then visits every directory from the filesystem root through the selected working directory in order. Within each directory, `AGENTS.override.md` takes precedence over `AGENTS.md`. Duplicate files are included once. Each submitted input captures its own instruction revisions.

A `SYSTEM.md` replaces the built-in base prompt. An `APPEND_SYSTEM.md` adds to the selected base. Both [model prompts](#model-prompts) still apply. Code looks for each file independently in the current directory's `.clara/` first, then the global data directory.

Keep personal skills in `~/.clara/skills/<name>/SKILL.md` and project skills in `.clara/skills/<name>/SKILL.md` in the current working directory. Declare each skill's `name` and `description` in YAML or TOML front matter. A project definition wins by name. The agent opens the catalogued file and its resources with `read`. [Manage skills in the terminal](usage.md#skills).

## Prompt, theme and extension discovery

Code indexes Markdown templates in `prompts/`, JSON themes in `themes/` and extension files or packages in `extensions/`. Each directory is optional. The current directory's `.clara/` overrides same-name global entries. Template and theme names omit the file extension. Extension entries use their exact names.

Set `"theme": "ocean"` in `settings.json` to record a client theme preference. The terminal exposes this preference and the selected resource paths in `/status`. ACP clients can read them from [config/get](acp.md#clara-cloud-and-model-selection). Clients choose how to apply templates and themes. Discovery never executes extension code.
