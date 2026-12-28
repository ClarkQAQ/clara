# Tool groups

All groups start enabled. A session can inherit the current global choice, explicitly enable a group or explicitly disable it. An explicit choice survives a restart, even when it matches the global value. Resetting it to **Inherit** follows later global changes.

## Change what the agent can use

- **Code** — Use `/tools` to see the global, session and effective settings. Global changes update the [user configuration](configuration.md#tool-groups). Editors can use [ACP](acp.md#tool-groups).
- **Cloud** — Use **Settings → Personalization → Tool groups** for the current account, or **Conversation options → Tool groups** for one chat. A project contributes its workspace, instructions and available services. It has no separate tool-group setting.

For example, keep interactive windows off globally and allow them only in this Code session. One-shot `bash` belongs to `coding` and remains available.

```text
/tools global terminal off
/tools session terminal on
/tools session terminal inherit
```

Each model request uses a snapshot. Changes take effect on the next request, including after resume. They leave previous receipts and existing terminal windows intact. The visible tools also depend on the role, task grant, active workspace, configured services and account entitlements. A group switch cannot grant a missing tool. A subagent receives only tools allowed by both its grant and these settings.

Turning off `codemode` removes the script runtime and script-only tools. The model retains its granted direct tools (`read`, `bash`, `edit`, `write`, structured `reply` and eligible `handoff`). Disabling `context` removes `handoff`. The independent verifier keeps its internal runtime for `report_verification` and respects the other group settings. A personal agent needs both `codemode` and `messages` to deliver a reply with `message_send`.

## Inspect the actual interface

In [Code Mode](../../pkg/codemode/README.md), use `return await api()` for the current catalog or `return await api("clara__terminal")` for a specific namespace. To export the callable catalog with its available JSON schemas, run:

```js
return ALL_TOOLS.map(({name, group, namespace, direct, inputSchema, outputSchema}) =>
  ({name, group, namespace, direct, inputSchema, outputSchema}))
```

The group is the preference key. The namespace is the discovery and task selector. For example, the `terminal` group exposes `clara__terminal__list`. Call it as `tools.clara__terminal__list({})` or `tools.clara.terminal.list({})`. Use `clara__terminal` to grant that namespace to a child. The separate `clara` namespace covers host tools such as `list_models` where available.

A tool marked `direct` is also available outside scripts. Provider-only declarations such as `handoff` are visible through [the Go SDK](core.md#code-mode-and-handoff). For a particular task, use its filtered tools and handoff grant with `core.ScriptDefinitions(items, handoff, groups)`. See [the group mapping](../../pkg/core/tool_groups.go) and [Cloud action schemas](../../internal/agent/management_catalog.go).

## Pi Roam capability reference

Names below identify Clara's existing operations. Inspect the live schema before calling them. In particular, Cloud project and conversation actions take Clara account IDs and existing Clara fields, with the action selected by the tool name.

| Pi Roam category | Clara group | Available interface and scope |
| --- | --- | --- |
| Agent to agent | `agent_to_agent` | Cloud personal agent, `clara__agent_to_agent__send`, `answer`, `stop` for ordinary conversations. |
| Board | — | No board service. |
| Code mode | `codemode` | `codemode`, `api()`, `ALL_TOOLS`, `tools` and the script store. |
| Coding | `coding` | `read`, `edit`, `write`, `bash`, search, filesystem helpers and retained output where available. |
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

Clara also groups planning and goals (`plan`), questions (`questions`), skills (`skills`), web access (`web`), media (`media`), waiting (`runtime`), and Cloud knowledge, calendar, delivery and trash operations (`knowledge`, `calendar`, `messages`, `trash`). Unclassified SDK tools use `custom`. Categories without an implementation have no switch.
