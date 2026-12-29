# Tool groups

Clara exposes up to seven direct tools. `read`, `view`, `write`, `edit` and `shell` also work in scripts. Only the model calls `codemode` and `handoff`. All other built-ins and MCP tools run through Code Mode. Availability depends on the role, task grant, active workspace, configured services and account entitlements.

## Inspect the actual interface

In [Code Mode](../../pkg/codemode/README.md), use `return await api()` for the current catalog or `return await api("clara__terminal")` for a specific namespace. To export the callable catalog with its available JSON schemas, run:

```js
return ALL_TOOLS.map(({name, group, namespace, direct, inputSchema, outputSchema}) =>
  ({name, group, namespace, direct, inputSchema, outputSchema}))
```

Inspect only the tools needed for the task. `return await api("clara__context__list")` shows the current host's search fields and return type. Code uses turn and occurrence cursors. Cloud exposes conversation, sequence and feedback filters according to the active role. Inspect `clara__session` for cross-session tools. Cloud includes project operations under `clara__project` and personal automation rules under `clara__automation`. Each accepts its own fields, with the action determined by its name.

The group identifies a capability in the catalog and execution history. The namespace is the discovery and task selector. For example, the `terminal` group exposes `clara__terminal__list`. Call it as `tools.clara__terminal__list({})` or `tools.clara.terminal.list({})`. Use `clara__terminal` to grant that namespace to a child. The `model` group uses the `clara__model` namespace.

A tool marked `direct` is also available outside scripts. Provider-only declarations such as `handoff` are visible through [the Go SDK](core.md#code-mode-and-handoff). For a particular task, use its filtered tools and handoff grant with `core.ScriptDefinitions(items, handoff)`. See [the built-in catalog](../../pkg/tool/catalog/catalog.go) and [Cloud session tools](../../internal/agent/tools/session/tools.go) and [project tools](../../internal/agent/tools/project/tools.go).

## Sessions on the same computer

`clara__session__list` searches all saved Code projects in the same Clara home. It excludes the caller and returns IDs and supported actions. Filter by `project_id` (a local directory), `archived` or `query` (title, message text or attachment name). Code orders by update time. Use `next_cursor` to keep paging. The default page contains 100 sessions and the caller can choose a different `limit`.

```js
const target = await tools.clara__session__make({ cwd: "/work/service", title: "API review" })
return await tools.clara__session__send({ id: target.id, text: "Review the API changes." })
```

A send stores an ordered request in the local session database. An open target handles it in its owning process. When the target is closed, the sender opens it in the current process with the target's working directory and settings. The temporary worker closes after the run and its child tasks finish. There is no background service. The worker lives only as long as the process. The owner checks the inbox every 200 ms, and the sender checks the receipt every 50 ms until delivery or cancellation. These intervals determine wake-up latency. A retry with the same request ID reads the same receipt. After a crash, an incomplete claim reports an uncertain outcome so the caller can inspect history before deciding whether to retry.

Use `clara__session__answer` for run status and final answers and `clara__session__config` for settings, pending questions and plans. `send` can steer an active turn, enqueue a follow-up, answer a pending batch with `turn_id` and `user_input`, or pass a `message_id` and `plan_action`. Read `queue` before modifying it. Pass its current version as `queue_version` with `queue_action` set to `resume`, `steer` or `remove`. The latter two require `message_id`. `stop` interrupts the active turn. `configure` updates a saved session. A directory change on a session open in another client takes effect when that client reopens the session. `archive` sets or clears `archived` on idle sessions. `remove` deletes an idle, unarchived session.

## Pi Roam capability reference

Names below identify Clara's existing operations. Inspect the live schema before calling them. In particular, Cloud project and conversation actions take Clara account IDs and existing Clara fields, with the action selected by the tool name.

| Pi Roam category | Clara group | Available interface and scope |
| --- | --- | --- |
| Agent to agent | `session` | Use `send`, `answer`, `queue` and `stop` under `clara__session`. |
| Board | — | No board service. |
| Code mode | `codemode` | `codemode`, `api()`, `ALL_TOOLS`, `tools` and the script store. |
| Coding | `coding` | Use `read`, `view`, `edit` and `write` on files. Run directory listings and workspace searches with `shell`. Continue retained output with `read({ref, byte_offset})`. |
| Context | `context` | Use `clara__context` for `list` with optional filters, `read`, `compress` and `fold`. The model can also use `handoff`. |
| Document | `document` | Use `clara__document__ocr` with a configured [tool channel](channels.md). |
| Documentation | — | No built-in product documentation service. |
| Instructions | `coding` | Use ordinary `read`, `write` and `edit` with instruction files. Project instructions still apply to the session. |
| MCP server | `mcp` | Discover `mcp__SERVER__TOOL` with `api()` or `searchTools()`. |
| Model | `model` | Both hosts offer `clara__model__list`. Configure a target conversation with `clara__session__configure`. |
| Places and things | `source`, `library`, `transfer` | Cloud lists available sources with `clara__source__list`, manages library entries with `clara__library` and copies or moves across sources with `clara__transfer`. |
| Plugin | — | Use `read` for skill files. Code indexes extension paths in [settings](configuration.md#prompt-theme-and-extension-discovery). |
| Port forward | — | No port forwarding service. |
| Project | `project` | Cloud `clara__project__` actions `make`, `list`, `configure`, `remove`, `move` and `reorder`. |
| Session | `session` | Code and Cloud support `list`, `make`, `config`, `configure`, `send`, `answer`, `queue`, `stop`, `archive` and `remove`. |
| Subagent | `subagent` | Use `clara__subagent` for `list`, `spawn`, `config`, `configure`, `send`, `answer`, `wait`, `stop` and `close`. |
| Terminal | `terminal` | `clara__terminal` for [interactive windows](terminals.md). |
| Widget | — | No widget runtime. |

Additional groups include `plan`, `question`, `web`, `image`, `speech`, `runtime` and `verification`. Cloud also provides `settings`, `billing`, `reminder`, `automation`, `inbox`, `outbox`, `channel`, `message`, `face` and `tick` according to the current role. Unclassified SDK tools use `custom`.
