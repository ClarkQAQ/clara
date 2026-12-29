# Configure Clara Code

Use `/status` to see the active settings and `/model` to try a different selection. The [example TOML](../../cmd/clara-code/config.example.toml) covers all settings. Start with the provider you use and add project overrides only where needed.

## First launch

Choose **Sign in with Clara Cloud** to open a browser and load your account's [available models](#clara-cloud-models). To connect directly, choose **Configure a model provider** and enter its ID, protocol, base URL and model ID. Supply a key and token limits if needed. Shift+Tab goes back and Esc returns to the menu.

The last step saves your selection in the user `config.toml` and preserves existing interface preferences. Demo, resume and ACP sessions skip this menu.

## Configuration files and precedence

Find the data directory below, or set `CLARA_CODE_HOME` to use another directory on any supported platform.

| Platform | Default data directory |
| --- | --- |
| Linux | `~/.local/share/clara-code`, or `clara-code` under `XDG_DATA_HOME` when set |
| macOS | `~/Library/Application Support/ClaraCode` |
| Windows | `%LOCALAPPDATA%\ClaraCode` |

Clara resolves `--cwd` first. Later sources take precedence over earlier ones.

1. Built-in defaults.
2. `config.toml` in the data directory.
3. `.agents/clara-code.toml` in each directory from the canonical Git root to the selected working directory. Outside Git, Clara loads only the selected directory's file.
4. `CLARA_CODE_*` environment overrides.
5. Repeated `-c/--config key=value` overrides in argument order.
6. Dedicated `-m/--model` selection.

Resume reloads the saved working directory's configuration and reapplies environment and CLI overrides. A project file can define commands, provider URLs, headers and credentials. The data directory and working directory are resolved independently.

Each TOML file can contain up to 1 MiB. If saving a default would exceed that size, the file stays unchanged. For older files, move top-level `endpoint`, `protocol`, `api_key_*` and `[models]` values into the tables below. Saved sessions remain usable.

## Model providers

The provider key picks a service. The model key picks an entry within its catalog. Replace the example URL, credential and capabilities with values supported by your endpoint.

```toml
model = "deepseek-flash"
model_provider = "gulugulu"
model_reasoning_effort = "high"
plan_mode_reasoning_effort = "high"
default_plan_mode = true
disable_plan_mode_on_approval = true

[model_providers.gulugulu]
name = "Gulugulu"
base_url = "https://gateway.example/v1"
wire_api = "responses" # or completions
api_key = "REPLACE_ME"
request_max_retries = 3
stream_idle_timeout_ms = 120000

[model_providers.gulugulu.models.deepseek-flash]
context_window = 1048576
input_modalities = ["text", "image"]
default_reasoning_level = "high"
supported_reasoning_levels = ["low", "high", "max"]
```

### Requests and retries

- Set `wire_api` to `responses` or `completions`. Set `api_key` or override it with `CLARA_CODE_API_KEY`. Providers can also supply literal or environment-backed headers.
- Set total request and stream idle deadlines independently. `request_max_retries` covers eligible connection and stream failures, including unexpected EOF, per model step. The default is three retries after 5, 10 and 20 seconds. A valid provider delay can override the wait. Zero disables retries.
- For DeepSeek Responses models, Code sends the saved `reasoning_text` with the tool call even when it also has an encrypted reference. If an upstream explicitly asks for missing reasoning, Code retries the model step with the saved text and tool results. This uses the same retry budget and leaves completed tools untouched. A generic HTTP 400 does not trigger this recovery.
- Add an API `id` when the catalog name differs from the upstream ID. Entries also support names, descriptions, priority, visibility, context and output budgets, modalities, reasoning, summaries, verbosity and parallel tool calls. With no modalities listed, Clara allows text and images.
- For Responses, explicit effort applies to configured aliases too. Use `default_reasoning_summary = "none"` to omit `reasoning.summary`. The wire accepts `auto`, `concise` and `detailed`.

### Session or user default

Choose **Current session only** in [`/model`](usage.md#model-and-reasoning-selection) when a project supplies the provider or changes its mapping. A user default must resolve to the same provider and model using the user file alone.

**Set as user default** updates the following fields and preserves other settings and comments. Project, environment and CLI overrides still apply to new sessions. Existing sessions retain their selections.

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

```toml
model_provider = "clara-cloud"
model = "coding"
model_reasoning_effort = "high"
plan_mode_reasoning_effort = ""
runtime_mode = ""
```

Clara keeps the login, credentials and catalog outside TOML. The virtual provider uses `clara-cloud`, prepending `@` until the name is unique if a local provider already owns it. Use the full alias and provider ID shown by `/model`.

The catalog includes models enabled for in-app access under the same tier and billing rules as the WebUI. It supplies modalities, token budgets and reasoning levels. Code refreshes it at login, on opening a Cloud conversation and in `/model`. One turn reuses its catalog.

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
  -c 'model_provider="gulugulu"' \
  -c 'plan_mode_reasoning_effort="max"' \
  -c 'tui.status_line=["model","context","directory"]'
clara-code -c 'model_providers."my.gateway"={base_url="http://localhost:8080/v1",wire_api="completions"}'
```

Each `-c` splits at the first `=`. Values parse as TOML with a string fallback. Dotted and quoted keys, arrays and inline tables work. Tables merge by key and arrays replace the previous array. Errors identify the source and path while masking secrets.

## Terminal UI

Set `[tui]` options for color, Markdown, animation, hints and previews. Under `[tui.keymap.<context>]` remap actions for `composer`, `picker`, `question` or `rewind`. Key conflicts within a context stop startup. Text entry, IME and bracketed paste keep their native behavior.

```toml
[tui]
prompt_suggestions = true
expand_steps = false
status_line = ["state", "model", "context", "session_cache_efficiency", "round_cache_efficiency"]
```

`prompt_suggestions` defaults to true for the terminal and [ACP editors that opt in](acp.md#prompt-suggestions). Set it to false in the user or project configuration, or run `clara-code -c tui.prompt_suggestions=false` for one launch. This setting remains local when using a Cloud model. Static input examples stay available.

Each eligible reply can trigger one background model request. It reuses the main request's model, reasoning effort, instructions, tools and cache key when present. Clara appends the reply and prediction instructions to the same input prefix. The provider determines actual cache hits. High reasoning effort can increase latency and cost. `/status` includes prediction tokens in total usage and reports their cache efficiency separately from the main session and round.

The `expand_steps` preference applies only to compatible ACP clients. In the TUI, [execution steps](terminals.md#single-commands-and-execution-steps) stay visible. Direct calls use up to two wrapped rows for the command and two for its output by default. Positive `tool_output_lines` values override the output length. Zero hides output previews for direct calls and scripts. Errors remain visible. Remap **Ctrl+O** with `toggle_steps` under `[tui.keymap.composer]`.

Add `directory` or `git_branch` to the list or use `[]` to hide the left fields. The order is the display order.

- **Context** shows the latest measured request or an estimate marked `≈` after compaction. Percentages subtract a 12,000-token baseline. Cumulative usage appears in `/status`.
- **Cache efficiency** divides cached input tokens by all input tokens over the session or the current run, including tool continuations and steering. While idle, the round field shows the last run. Counters survive recovery, model changes and compaction. New sessions and forks start fresh. Incomplete data or no input shows `unknown`. A reported zero shows `0.0%`.

## Tool deadlines

| Setting | What it controls |
| --- | --- |
| `tools.default_timeout_seconds` and `tools.timeouts` | Ordinary tool deadlines and named overrides |
| `tools.parallel` | Concurrent independent reads |
| `tools.task_concurrency` and `tools.task_wait_seconds` | Number of child tasks and one wait interval. Children continue after a wait expires. |
| `tools.output_bytes` | Output page size. Use `read_output` for the rest, even after reopening the session. |
| `tools.shell.timeout_seconds` | Default command deadline in seconds, from 1 to 86400. The `shell` argument `timeout` overrides it. Omit for no separate command deadline. |
| `tools.shell.buffer_bytes` | Bytes of already-read process output retained after polling. Zero or omission retains 1 MiB. Unread output remains available. |
| `tui.input_bytes` | Local submission size. Rejected drafts remain editable. |

`tools.timeouts.shell` overrides `tools.default_timeout_seconds` for the entire tool call. The earlier of the tool and command deadlines applies. [Interactive terminals](usage.md#background-commands) run separately.

When upgrading, rename `[tools.bash]` to `[tools.shell]` and `tools.timeouts.bash` to `tools.timeouts.shell`. Apply the same changes to older `exec_command` settings and remove `yield_seconds`. Legacy keys fail validation in user and project files and in `-c` overrides. Clara also checks the user file before saving a selection. Use the current MCP identifier for each named timeout.

## Web search and fetch

```toml
[tools.web_search]
provider = "deepseek"
api_key_env = "DEEPSEEK_API_KEY"
fetch_enabled = true
query_runes = 1024
results = 50
```

Choose `deepseek` with a key environment variable (default endpoint `https://api.deepseek.com`) or `openserp` with the instance `base_url`. Both enable `web_search` for Code and ACP. Fetching individual pages requires `fetch_enabled = true`. Omit the provider to disable both tools.

## MCP servers

Set `enabled` on each `[mcp_servers.<name>]` entry. Code supports stdio and HTTP transports, headers, environment variables and separate connection and tool deadlines. Use `[acp_agents]` for external ACP roles.

A positive `tool_timeout_sec` on a server applies to every call to that server, including calls by subagents. Otherwise Code uses the tool's [Code Mode identifier](../../pkg/codemode/README.md) in `tools.timeouts`, falling back to `tools.default_timeout_seconds`. Keep the original server name in `[mcp_servers.<name>]` even when its script identifier contains a hash.

Leave `protocol_version` empty for automatic negotiation. To pin a version for a single launch of an existing `auv` server, use `clara-code -c 'mcp_servers.auv.protocol_version="2025-03-26"'`. This starts the handshake with `initialize`. [Diagnose startup](usage.md#mcp-connections)

## Context window and compaction

Clara Code uses the raw model window from the Cloud catalog or the provider model’s `context_window`. If the window is unknown, it estimates 262,144 tokens. The model’s `max_output_tokens` controls generation separately.

```toml
[compaction]
reserve_tokens = 16384
background_tokens = 32768
keep_recent_tokens = 20000

[model_providers.gateway.models.coding.compaction]
reserve_tokens = 32768
```

All three settings are nonnegative token counts. The first table shows the shared defaults. The second table changes one value for the direct model `gateway/coding`. Omit a model key to inherit its global value. Cloud aliases inherit the catalog’s effective compaction settings for each model unless a local `[compaction]` key overrides them. Code also accepts launch overrides such as `-c compaction.background_tokens=0`. Saved percentage settings have no effect.

| Setting | Effect |
| --- | --- |
| `reserve_tokens` | When estimated input exceeds the window minus this reserve, finish compaction before sending the request. |
| `background_tokens` | Start a background summary this many tokens before the blocking threshold. Set to 0 to disable background summaries. |
| `keep_recent_tokens` | Target for keeping recent messages and complete tool exchanges intact. Active input and tool boundaries can change the exact amount. |

Both thresholds use strict greater-than comparisons and stop at zero. Summary requests use the selected provider’s `request_max_retries` setting, including zero. Background summaries can continue between turns until the conversation closes. With a 128,000-token window and the shared defaults, background work can start above 78,848 tokens. The next request waits for compaction above 111,616 tokens. `/status` and `/context` show the current thresholds. See [context checkpoints and compaction](prompts.md#window-budgets-and-compaction) for request accounting and recovery.

## Rules and skills

| Scope | Rules | Skills |
| --- | --- | --- |
| User data directory | `AGENTS.md` | `skills/<name>/SKILL.md` |
| Project, from repository root down | `AGENTS.md` | `.agents/skills/<name>/SKILL.md` |

Declare a skill's `name` and `description` in YAML or TOML front matter. Clara checks rules each step, includes the initial rules in full and appends changes as needed. It loads skill bodies on demand. [Manage skills in the terminal](usage.md#skills)
