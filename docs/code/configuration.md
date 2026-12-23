# Configuration

## First launch

An interactive launch without a model offers **Sign in with Clara Cloud** and **Configure a model provider**. Existing interface preferences are retained. Demo, resume and ACP skip this menu.

Cloud sign-in opens a browser and loads the models available to your account in the Cloud application. No local model API key is required. See [Using Clara Cloud](usage.md#using-clara-cloud) for sign-in, device access and sign-out.

For a local provider, enter a provider ID, protocol, base URL and model ID. The API key and token limits are optional. The key is masked as you type. Use Shift+Tab to go back or Esc to return to the initial menu. The last step writes the provider and model to the user’s `config.toml`.

## Configuration files and precedence

The data directory depends on the platform.

| Platform | Default data directory |
| --- | --- |
| Linux | `~/.local/share/clara-code`, or `clara-code` under `XDG_DATA_HOME` when set |
| macOS | `~/Library/Application Support/ClaraCode` |
| Windows | `%LOCALAPPDATA%\ClaraCode` |

`CLARA_CODE_HOME` overrides this directory on all platforms. See [config.example.toml](../../cmd/clara-code/config.example.toml) for the complete schema. Migrate legacy top-level `endpoint`, `protocol`, `api_key_*`, and `[models]` settings to the provider and model tables below. Set `model_provider` and `model` to select them directly. This configuration migration preserves saved sessions.

The loader accepts up to 1 MiB per TOML file. Saving a user default that would exceed this size leaves the file unchanged.

Clara applies configuration sources in order, from lowest to highest precedence.

1. Built-in defaults.
2. `config.toml` in the data directory.
3. `.agents/clara-code.toml` in each directory from the canonical Git root to the selected working directory. Outside Git, Clara loads only the selected directory's file.
4. `CLARA_CODE_*` environment overrides.
5. Repeated `-c/--config key=value` overrides in argument order.
6. Dedicated `-m/--model` selection.

Clara resolves `--cwd` before discovering files. Resuming a session reloads configuration for its saved working directory and reapplies CLI and environment overrides. Project configuration has full authority over commands, providers, headers, and authentication. Use project configuration you intend to run. Clara resolves the data directory and working directory independently of project files.

## Model providers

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

Providers authenticate with `api_key` in their configuration table. `CLARA_CODE_API_KEY` can override that value. Keep actual keys out of version control. Providers also support literal and environment-backed HTTP headers, total request deadlines, and stream idle deadlines. `request_max_retries` sets one budget per model step for eligible connection and stream failures, including an unexpected EOF. The default is 3. Set it to 0 to disable retries. The activity line reports timeouts and connection failures, and diagnostics redact authentication.

Model catalogs drive request behavior and the `/model` selectors for provider, model, and reasoning effort. Each model can specify an API `id`, display name, description, priority, visibility, context and output budgets, modalities, reasoning levels, summary, verbosity, and parallel tool calls. Omitted modalities default to text and image. Omitted reasoning metadata retains permissive defaults. Setting an explicitly unsupported reasoning level fails.

Agent and Plan keep independent session settings. If the Plan reasoning level is omitted, it inherits Agent's. Switching models retains the conversation, resets incompatible saved levels and reports the reset.

Choosing **Set as user default** in [`/model`](usage.md#model-and-reasoning-selection) updates only `model_provider`, `model`, `model_reasoning_effort`, `plan_mode_reasoning_effort` and `runtime_mode` in the user’s `config.toml`. Empty settings clear previous choices for model defaults, Plan inheritance and standard runtime mode. Clara preserves comments, other settings and project files. Project, environment and command-line overrides continue to take precedence when you run `/new` or restart. Saved conversations retain their own selections.

A local provider and its model mapping must also resolve in the user file alone. For example, a project can map `coding` to `team-v2` while the user configuration maps it to `personal-v1`. The project mapping can be selected for the current session only. Clara does not copy provider definitions into the user file.

The optional top-level `runtime_mode` accepts `"ultra"`, `"persistent"` or `""` for new sessions. Existing sessions keep their own selection. See [Runtime modes](usage.md#runtime-modes).

`default_plan_mode` sets the initial mode for new conversations and defaults to `true`. Clara remembers the selected mode for each saved conversation.

`disable_plan_mode_on_approval` defaults to `true`. When you approve a plan in the terminal, the conversation that executes it switches to Agent mode for subsequent messages. Set this option to `false` to keep Plan mode for follow-ups. The approved work always runs in Agent mode. Use `/status` to check this setting.

The Responses provider recognizes configured model IDs, including custom deployment aliases, so it sends explicit Agent and Plan reasoning effort for those IDs as well as models in the built-in reasoning catalog. Set `default_reasoning_summary = "none"` to disable summaries by omitting `reasoning.summary` from requests. The wire values are `auto`, `concise`, and `detailed`. `none` affects only the summary.

## Clara Cloud models

Clara Code adds one virtual provider for the current login. The usual ID is `clara-cloud`. If that ID already belongs to a local provider, Clara Code uses `@clara-cloud`, adding another leading `@` for each further collision. The model picker displays the Cloud host and the model list shows the provider ID. Use the provider ID and full alias to distinguish models with the same name.

```toml
model_provider = "clara-cloud"
model = "coding"
model_reasoning_effort = "high"
plan_mode_reasoning_effort = ""
runtime_mode = ""
```

The saved selection follows the current login. The instance, credentials and catalog stay outside `config.toml`. After switching instances, Clara looks up the same alias. If that alias is unavailable, choose another model. If an effort is no longer available, Clara reports the change and uses the model default for the affected mode without modifying your user file. A Plan fallback stays independent of Agent in that conversation. To share the Agent level again, choose **Inherit Agent** in `/model`.

Cloud controls which application models your account can use, with the same plan and billing rules as the WebUI. API-only models are excluded. The catalog supplies input modalities, token budgets and reasoning levels with display names. A model without explicit levels uses its own default. Clara refreshes the catalog on sign-in, on opening a Cloud conversation and when you open `/model`. Steps within a turn reuse the catalog.

## Environment variables

You can configure a live model for a launch through environment variables.

```sh
export CLARA_CODE_ENDPOINT='https://gateway.example/v1'
export CLARA_CODE_PROTOCOL='responses' # or completions
export CLARA_CODE_MODEL='your-model'
export CLARA_CODE_API_KEY='your-key'
./clara-code
```

`CLARA_CODE_MODEL_PROVIDER` and `CLARA_CODE_MODEL` select the provider and model. Clara also reads `CLARA_CODE_MODEL_REASONING_EFFORT` (which takes precedence over `CLARA_CODE_EFFORT`), `CLARA_CODE_PLAN_MODE_REASONING_EFFORT`, and `CLARA_CODE_AUTO_COMPACT_CONTEXT_PERCENT`. `CLARA_CODE_ENDPOINT`, `CLARA_CODE_PROTOCOL`, and `CLARA_CODE_API_KEY` apply only to the provider selected at the environment layer. The `CLARA_CORE_*` fallback is reserved for standalone framework examples.

## Command-line overrides

```sh
clara-code --cwd /path/to/project \
  -c 'model_provider="gulugulu"' \
  -c 'plan_mode_reasoning_effort="max"' \
  -c 'tui.status_line=["model","context","directory"]'
clara-code -c 'model_providers."my.gateway"={base_url="http://localhost:8080/v1",wire_api="completions"}'
```

Clara splits overrides at the first `=` and parses values as TOML, falling back to strings for invalid TOML values. Overrides support dotted and quoted keys, arrays, and inline tables. Tables merge by key, while arrays replace the entire value. Unknown settings and unsupported values produce errors with the configuration source and path. Errors redact secret values.

## Terminal UI

`[tui]` controls color, Markdown, animation, hints, preview size, and ordered status fields. `[tui.keymap.<context>]` remaps existing actions for `composer`, `picker`, `question`, and `rewind`. The [example configuration](../../cmd/clara-code/config.example.toml) lists every action. Conflicts within one context cause startup to fail. Printable text, IME, and bracketed paste keep their normal input path. Hints use the configured keys.

`tui.status_line` selects and orders `state`, `model`, `context`, `directory`, `git_branch`, `session_cache_efficiency`, and `round_cache_efficiency`. An empty array hides the left status fields. Existing configurations keep their default field list.

```toml
[tui]
status_line = ["state", "model", "context", "session_cache_efficiency", "round_cache_efficiency"]
```

Cache efficiency divides cached input tokens by all input tokens. Session efficiency sums this conversation's model requests. Round efficiency sums every model step in the current agent run, including tool continuations and steering. It shows the most recent run while idle. Each ratio is weighted by input tokens. Counters survive recovery, model changes, and compaction. New and forked sessions start fresh. Missing cache reports, incomplete legacy accounting, or an empty input denominator display `unknown`. An explicitly reported zero displays `0.0%`. `/status` also shows both metrics.

The context status field shows total tokens from the most recent valid request. Immediately after compaction it shows the estimated size of the replacement context with an `≈` prefix until the next provider measurement. The percentage calculation subtracts a 12,000-token baseline. Cumulative usage appears separately in `/status`, and unavailable usage appears as `unknown`.

## Tool deadlines

Set tool call deadlines globally or per tool. Command yield and runtime defaults are separate, with explicit model arguments taking precedence.

Use `tools.default_timeout_seconds` for the ordinary call deadline and `tools.timeouts` for named overrides. `tools.parallel` sets the number of concurrent independent reads. `tools.task_concurrency` controls child tasks and `tools.task_wait_seconds` sets one wait interval. Tasks continue after the wait expires.

`tools.output_bytes` sets the tool result page size. Long results are saved under the Code home directory and can be resumed with `read_output` after reopening a session. `tools.exec_command.buffer_bytes` sets the snapshot tail size. Polling collects all unread output. Set `tui.input_bytes` to enforce a local submission limit while preserving the editable draft.

## Web search and fetch

Set `[tools.web_search]` to enable web search for Code and ACP sessions.

```toml
[tools.web_search]
provider = "deepseek"
api_key_env = "DEEPSEEK_API_KEY"
fetch_enabled = true
query_runes = 1024
results = 50
```

Use `provider = "deepseek"` with the name of an environment variable in `api_key_env`. Its default `base_url` is `https://api.deepseek.com`. Use `provider = "openserp"` with the instance URL in `base_url`. Leave `provider` unset to disable the tools.

Both providers expose `web_search`. Set `fetch_enabled = true` to also expose `web_fetch` for loading the contents of an individual page. Fetching is disabled by default.

## MCP servers

MCP servers support stdio and HTTP, headers, environment variables, and separate connection and tool call deadlines. Use `enabled` to control which servers connect. External ACP agents have their own entries under `[acp_agents]`.

Set `protocol_version` under a server's `[mcp_servers.<name>]` table to request a specific handshake version. For example, `auv 0.0.43` connects with `protocol_version = "2025-03-26"`, which starts with `initialize`. Omit the field or set it to an empty string for automatic negotiation. Override an existing `auv` entry for one launch with `clara-code -c 'mcp_servers.auv.protocol_version="2025-03-26"'`.

See [MCP connections](usage.md#mcp-connections) for startup behavior and connection status.

## Context window and compaction

For Cloud models with a known context window larger than their maximum output, Clara reserves that output budget. A 128,000-token window with 16,000 output tokens leaves 112,000 tokens for input.

For local models, `context_window` is the model's raw token limit. The effective window defaults to 95% of that limit and can be set with `effective_context_window_percent`. Automatic compaction defaults to 90% of the raw window, matching the local Codex reference. Set `auto_compact_context_percent` (1–100) at the root for the application default or under an individual model to override it. `CLARA_CODE_AUTO_COMPACT_CONTEXT_PERCENT` overrides the root setting. Clara caps resolved percentages at 90% of the raw window.

The effective window also caps the trigger. The model's `max_output_tokens` applies to the summary request just as it does to ordinary calls. Omit it to use the provider's default. Models without a declared `context_window` use a 256K-token estimate for compaction.

Clara uses the latest applicable upstream token count plus subsequent additions to decide when to compact. A successful `/compact` or automatic compaction keeps recent user text, current task attachments and one handoff. A failed or truncated summary leaves the previous history available. See [Prompt and Context Architecture](prompts.md) for the accounting and retention rules.

## Rules and skills

Put global rules in `AGENTS.md` in the data directory and global skills in `skills/<name>/SKILL.md`. Project rules load from the Git root downward. Project skills live in `.agents/skills/` at the applicable directory. Skill files declare `name` and `description` in YAML or TOML front matter.

Clara checks rules on each model step, includes them in full in the initial prefix, and updates that context only when rules change or are removed. Skill bodies load only when requested.

## Prompt composition

Clara uses a Codex-derived base prompt with native-path and actual-tool adaptations. Responses sends the base prompt through top-level `instructions`, while Completions uses its system message. Developer policy and initial rules and environment stay at the front. Later requests retain that prefix and append updates when context changes, including changes to the environment date, time zone, paths, or permissions. Clara presents this context with readable AGENTS headings and `<environment_context>` in place of management JSON wrappers. See the [base prompt attribution](prompts.md#local-codex-comparison).

An independent, optional model-window checkpoint preserves prefix placement across recovery. Branching and successful compaction rebuild a fresh prefix. Context management stays separate from the raw conversation and terminal replay. Provider caching depends on the endpoint.
