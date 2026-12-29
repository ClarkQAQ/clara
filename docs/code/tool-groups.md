# Tool groups

Cloud, Code and the SDK enable all tool groups. Availability depends on the role, task grant, active workspace, configured services and account entitlements. Earlier account, configuration and session choices that disabled groups have no effect, including when a session resumes.

## Inspect the actual interface

In [Code Mode](../../pkg/codemode/README.md), use `return await api()` for the current catalog or `return await api("clara__terminal")` for a specific namespace. To export the callable catalog with its available JSON schemas, run:

```js
return ALL_TOOLS.map(({name, group, namespace, direct, inputSchema, outputSchema}) =>
  ({name, group, namespace, direct, inputSchema, outputSchema}))
```

Inspect only the tools needed for the task. `return await api("message_search")` shows the current host's search fields and return type. Code uses turn and occurrence cursors. Cloud exposes conversation, sequence and feedback filters according to the active role. In a personal Cloud session, use the individual `clara__project`, `clara__session`, `clara__agent_to_agent`, `clara__instructions` and `clara__review` tools for those operations. Each accepts its own fields, with the action determined by its name.

The group identifies a capability in the catalog and execution history. The namespace is the discovery and task selector. For example, the `terminal` group exposes `clara__terminal__list`. Call it as `tools.clara__terminal__list({})` or `tools.clara.terminal.list({})`. Use `clara__terminal` to grant that namespace to a child. The separate `clara` namespace covers host tools such as `list_models` where available.

A tool marked `direct` is also available outside scripts. Provider-only declarations such as `handoff` are visible through [the Go SDK](core.md#code-mode-and-handoff). For a particular task, use its filtered tools and handoff grant with `core.ScriptDefinitions(items, handoff)`. See [the group mapping](../../pkg/core/tool_groups.go) and [Cloud action schemas](../../internal/agent/management_catalog.go).

## Pi Roam capability reference

Names below identify Clara's existing operations. Inspect the live schema before calling them. In particular, Cloud project and conversation actions take Clara account IDs and existing Clara fields, with the action selected by the tool name.

| Pi Roam category | Clara group | Available interface and scope |
| --- | --- | --- |
| Agent to agent | `agent_to_agent` | Cloud personal agent, `clara__agent_to_agent__send`, `answer`, `stop` for ordinary conversations. |
| Board | — | No board service. |
| Code mode | `codemode` | `codemode`, `api()`, `ALL_TOOLS`, `tools` and the script store. |
| Coding | `coding` | `read`, `view`, `edit`, `write`, `shell`, search, filesystem helpers and retained output where available. |
| Context | `context` | Conversation or message search, context operations and handoff. |
| Document | `document` | Cloud document creation, reading, PDF and OCR operations where configured. |
| Documentation | — | No built-in product documentation service. |
| Instructions | `instructions` | Workspace instruction tools and Cloud personal `clara__instructions__read` and `write`. Project instructions still apply to the session. |
| MCP server | `mcp` | `mcp__SERVER__TOOL` under each configured server, plus Cloud `mcp_search`. |
| Model | `model` | Cloud `list_models`. Target conversation model changes use the session tools. |
| Places and things | — | Workspace paths and devices use their existing access model. No separate resource catalog. |
| Plugin | — | Code skills and configured MCP servers have their own groups. No plugin lifecycle tools. |
| Port forward | — | No port forwarding service. |
| Project | `project` | Cloud personal `clara__project__` actions `make`, `list`, `configure`, `remove`, `move` and `reorder`. |
| Review | `review` | Code change review and Cloud personal delegation verdicts (`clara__review__list`, `report`, `submit`) use distinct contracts. |
| Session | `session` | Cloud personal `clara__session__` actions `make`, `config`, `configure`, `archive`. `manage_conversations` handles listing, title, pinning, restore, delete, plans and queues. |
| Subagent | `subagent` | `clara__subagent` and host delegation helpers. |
| Terminal | `terminal` | `clara__terminal` for [interactive windows](terminals.md). |
| Widget | — | No widget runtime. |

Clara also groups planning and goals (`plan`), questions (`questions`), skills (`skills`), web access (`web`), media (`media`), waiting (`runtime`), and Cloud knowledge, calendar, delivery and trash operations (`knowledge`, `calendar`, `messages`, `trash`). Unclassified SDK tools use `custom`.
