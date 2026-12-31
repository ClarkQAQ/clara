# Customize Clara in a fork

Keep downstream differences in [custom/](../custom). Built-ins under [modules/](../modules) use the same source layout and selection rules. Each directory contains a `module.json` and the parts of the feature it owns. The [calendar](../modules/calendar) has its actual pages, editor, Go service, RPC methods, reminder tools, recovery, database schema, protocol and tests together. There is no runtime loader. Rebuild after changing the composition.

## Build and inspect

The repository tracks generated bindings, Ent clients, Protobuf clients, routes and API documentation. An unchanged checkout can compile the three Go commands with `go build ./cmd/...`. A distributable Cloud binary also needs the Web build before compilation.

```sh
(cd web && bun install --frozen-lockfile)
go tool clara-modules plan
go tool clara-modules generate
(cd web && bun run build)
go build ./cmd/...
```

The [project tool](../cmd/clara-modules) uses the standard library and starts independently of the application. Run it at the repository root or from `web/`. Check in the resulting files with the source change.

| Command after `go tool clara-modules` | Result |
| --- | --- |
| `plan` | Inspect the declared graph, selected providers, missing requirements and replacements without writing. |
| `sync` | Update assembly, routes, translations, dependency declarations and Ent schema adapters. Use while iterating on bindings. |
| `generate` | Synchronize, lint and generate both RPC clients and API documentation, regenerate both Ent clients and run `go mod tidy`. |
| `generate --force` | [Rebuild generated Ent and RPC outputs](#rebuild-conflicted-outputs) from the selected sources, including after a merge. |
| `rpc`, `web`, `ent` | Refresh assembly and generate the corresponding Go RPC, TypeScript RPC or Ent outputs. Web development and builds run `web` automatically. |
| `packages [subdir]` | Print selected Go package patterns. Use `packages code` for Clara Code, including downstream replacements. |
| `review <integrated> <target>` | Inspect upstream changes overlapping fork edits, watched paths and takeovers. No checkout, merge or network request. |

## Override a single rule

To retry failed deliveries after five minutes, add `custom/site/module.json`.

```json
{
  "id": "site",
  "requires": ["automation"],
  "tracks": ["modules/automation/cloud/automation.go"],
  "provides": [
    {"point": "automation.retry", "from": "cloud", "symbol": "Retry", "replace": true}
  ]
}
```

Add `custom/site/cloud/retry.go`.

```go
package site

import (
    "time"

    ent "clara/ent/cloud"
)

func Retry(*ent.AutomationRun, error) time.Duration {
    return 5 * time.Minute
}
```

The [delivery loop](../modules/automation/cloud/automation.go) still owns transactional enqueue, deduplication and retry scheduling. The [automation page](../modules/automation/web/automations.tsx) can be replaced independently via `automation.page`. Run `go tool clara-modules generate` and `go test ./modules/automation/cloud`. Remove the custom directory and regenerate to restore the upstream rule.

## Add a page

Use `custom/notes/module.json` to declare a route and a workspace destination.

```json
{
  "id": "notes",
  "requires": ["cloud"],
  "routes": {"pages": {"notes": "/notes"}},
  "provides": [
    {"point": "workspace.pages", "key": "notes", "from": "web/page", "symbol": "destination"}
  ]
}
```

Implement `custom/notes/web/page.tsx` using the [workspace contract](../web/src/app/shell/module-pages.tsx).

```tsx
import { Notebook } from 'lucide-react'
import type { WorkspaceDestination } from '../../../web/src/app/shell/module-pages'
import { t } from '../../../web/src/shared/i18n'

export const destination: WorkspaceDestination = {
  routes: ['notes'],
  icon: Notebook,
  label: () => t('notes.title'),
  Page: ({ account, section }) => section
    ? <section className="workspace-page"><h1>{t('notes.title')}</h1><p>{account.email}</p></section>
    : null,
}
```

Define `custom/notes/web/messages.ts` with `export default { 'notes.title': ['笔记', 'Notes'] } as const`. The generated catalog participates in bilingual validation. Pages receive the signed-in account, active section and navigation callback. Inactive destinations receive an undefined section, so they can preserve state across navigation. For multiple routes and a lazy page see [the calendar destination](../modules/calendar/web/destination.tsx). Check `/notes` on direct entry, navigation and refresh. The same route data feeds the Cloud fallback, Vite and the PWA.

## Publish or consume a point

A manifest's `points` declare the extension names it owns. Each names the Go package or Web directory receiving the generated binding, the local `name` and, for Go, the local `type`. Declare `many` for a keyed map or `lazy` for a Web component loader. Keep callable contracts in a package both sides can import without introducing an import cycle. Check the generated value against the host type where it is consumed.

`provides` entries select a point, module-relative `from` path and `symbol`. A keyed point requires a `key`. One default and one explicit `replace: true` can occupy the same slot. Duplicate defaults, competing replacements, duplicate routes and conflicting dependency versions fail with the source directories. Directory order confers no priority. An override needs an existing default.

| Area | Contract and examples |
| --- | --- |
| Calendar | [calendar.page, calendar.editor and calendar.service](../modules/calendar/module.json). RPC and tools both call the selected [factory](../modules/calendar/cloud/service/service.go) returning [calendar.API](../modules/calendar/cloud/api.go). |
| Cloud | `cloud.methods` embeds original-service handlers. `cloud.rpc` accepts a [service registration](../internal/transport/rpc.go). Return the Connect path, HTTP handler and descriptor. Use `cloud.changes` for page change sources and `cloud.agent` for the optional execution runtime. |
| Agent | Add tool groups, categories and demo behavior through `agent.tools`, `agent.category` and `agent.demo`. Declare tool names in `tools`. To wrap or replace one existing tool, provide `agent.tool` with its exact tool name and a [transform function](../modules/agent/cloud/toolpolicy). The override map has no default entry for each tool. |
| Web routing | `web.routeChecks` validates matched paths and query parameters for the browser, PWA and Vite. Use relative imports with file extensions in these [early checks](../modules/storage/web/route-check.ts) because Vite loads them before enabling aliases. |
| Storage | `storage.scopes` supplies path validation by scope. [ScopeFor](../modules/storage/cloud/store.go) separates the actor recorded on a write from the account paying for the bytes. |
| Sharing | `sharing.targets` maps a node type to a [target](../modules/sharing/contract). The summary returns a destination kind for `sharing.destinations`. [Files](../modules/storage/cloud/share) and [knowledge pages](../modules/knowledge/cloud/share) reuse the same claim transaction. A grant failure rolls back the claim and count. Targets still require a stored node. |
| Code | [code.run, code.commands, code.acp, code.terminal, code.device](../modules/cli/module.json) select the CLI, additional subcommands, ACP, TUI and foreground device paths. |

## Selection and takeovers

Use `requires` for a hard module dependency and `when` on a provider for optional integration. Each missing hard requirement excludes dependents transitively. For example, calendar drops its Agent providers when the runtime is absent and keeps its page and RPC service. Cloud checks worker availability at startup. The CLI and container commands have separate import graphs.

Use `dependencies` for Web package versions and `goDependencies` for Go module versions. Maintain shared Web scripts and base dependencies in [package.base.json](../web/package.base.json). After regeneration, inspect `web/package.json`, `web/bun.lock`, `go.mod` and `go.sum`. Bun resolution uses local links in `modules/` and `custom/` pointing at `web/node_modules`. Go retains dependencies still imported by packages, tools or tests in the checkout.

For a takeover, give the replacement the same `id` and declare `"replaces": "modules/calendar"` in its manifest. Supply the contracts, entries and schemas that consumers still need. Replacements take over the entire selection for that ID. Use `tracks` for additional upstream files or directories that inform the implementation. If you edit upstream files directly, keep those edits focused and test the required behavior.

### Take over a shared module

Start with the parts whose public surface you need. To keep all existing account consumers working initially, copy [account](../modules/account) to `custom/identity`. Keep its manifest entries, including `id: "account"`, and add `"replaces": "modules/account"`. The directory name can differ from the ID. The same procedure works for [storage](../modules/storage) in `custom/files`. Both replacements can be active together.

Change the fork's implementation, run `go tool clara-modules generate` and rebuild. Commit the generated files along with the custom sources. Moving the replacement out of `custom/` and regenerating restores the built-in implementation. Keep the original directory available for upstream merges. A full takeover supplies the complete public surface used by callers. There is no file-by-file fallback to the replaced directory.

| Consumer | Stable reference |
| --- | --- |
| Go | `auth "clara/internal/selected/account/cloud"` or `blob "clara/internal/selected/storage/cloud"` |
| TypeScript, dynamic imports and CSS | `@clara/account/web/browser-session` or `@clara/storage/web/library-id` |
| Ent and Protobuf | Keep the existing client imports and logical `cloud/v1/…` paths. The active module supplies the definitions. |

Use these Go paths for imports between packages of the same module as well. In Web code use relative paths within a module. The [Go tool](../cmd/clara-modules/selected.go) reads selected sources and generates [Go bindings](../internal/selected) and [Web paths](../web/tsconfig.modules.json). Vite, TypeScript and the build scripts consume the same selection. A physical import of `clara/modules/…` or a relative Web path into a sibling module bypasses selection. Rerun `go tool clara-modules sync` after importing a new package or changing exports.

Go type aliases preserve type identity. Package variables are read at initialization. Expose live mutable state through methods or accessors. Exported generic signatures should use public types and explicit package aliases when package names differ from the last import path component.

Use `go list -deps ./cmd/clara-cloud` and `go list -deps ./cmd/clara-code` to check the production graph. In this example Cloud should include `clara/custom/identity/…` and `clara/custom/files/…` and omit the corresponding built-in paths. Test the actual login and file operations in the Web build. `go test ./...` and `go mod tidy` also inspect inactive sources still present in the checkout. To run the selected modules' tests with the Cloud integration suite, use `go test ./internal/server $(go tool clara-modules packages)`. Removing a required service without supplying its contract is a separate change to its consumers.

### Extend the original CloudService

The [service template](../modules/cloud/proto/cloud/v1/cloud.proto.tmpl) keeps the public service name and descriptor path. Each module owns its `proto/cloud/v1/cloud.rpc`, including imports, comments and RPC declarations. See [account](../modules/account/proto/cloud/v1/cloud.rpc) and [storage](../modules/storage/proto/cloud/v1/cloud.rpc). The tool assembles a single `cloud/v1/cloud.proto` in module ID order, deduplicates imports and reports duplicate method names with both source paths. Buf validates the assembled definition. Use method names and paths for lookups because descriptor positions can change.

A [cloud.methods provider](../modules/account/module.json) supplies an embedded handler group. Its `symbol` names a Go struct with a `Context` field. An optional `state` names a type in the same package. Its pointer is passed in the `State` field and shared by handlers of one server. See [observability](../modules/observability/cloud/api/observability.go). The [server](../internal/server/rpc.go) checks the composed implementation against the generated Connect interface.

For a single RPC override, use a separate module and embed the selected handler. Its `custom/site/module.json` can declare the following binding.

```json
{
  "id": "site",
  "requires": ["cloud", "account"],
  "provides": [
    {"point": "cloud.methods", "key": "account", "replace": true,
     "from": "cloud", "symbol": "SiteAPI", "factory": "New"}
  ]
}
```

In `custom/site/cloud/account.go`, initialize the embedded handler and override the desired method. All other methods remain promoted. A factory receives the context and, for a stateful provider, a second argument pointing at its server state.

```go
package site

import (
    "context"

    v1 "clara/internal/rpc/cloud/v1"
    "clara/internal/selected/account/cloud/api"
    "clara/internal/selected/cloud/cloud/endpoint"
    "connectrpc.com/connect"
)

type SiteAPI struct{ accountapi.AccountAPI }

func New(ctx *endpoint.Context) SiteAPI {
    return SiteAPI{AccountAPI: accountapi.AccountAPI{Context: ctx}}
}

func (s SiteAPI) GetAuthMethods(ctx context.Context, req *connect.Request[v1.GetAuthMethodsRequest]) (*connect.Response[v1.GetAuthMethodsResponse], error) {
    response, err := s.AccountAPI.GetAuthMethods(ctx, req)
    if err == nil {
        response.Header().Set("X-Site", "example")
    }
    return response, err
}
```

An override reuses the existing contract. To introduce additional methods, add their declarations to the custom module's `cloud.rpc` and implement them on the handler. For a new service use `cloud.rpc` in the manifest and define a regular `.proto` service.

## Contracts and data

- Put Ent sources under `schema/cloud/` or `schema/code/`. Embed `ent.Schema` in each entity. A dependent module contributes associations with `func ExtendAccount() []ent.Edge` or the corresponding entity name. The [calendar schemas](../modules/calendar/schema/cloud) illustrate how the account remains independent of calendar. The generated schema packages aggregate definitions for separate Cloud and Code clients.
- Put Protobuf files under `proto/cloud/v1/` inside each module. The generator assembles one logical Buf input. Keep `cloud/v1/...` imports, package names, RPC names and field numbers stable. New services can bind through `cloud.rpc`. The original service's methods live in each business's `cloud/api/`.
- Keep table names, indexes, defaults, edge directions, delete behavior and operation identifiers stable. Removing a module omits its schema and clients from generation. Leave existing data intact and avoid destructive migrations. Reinstall the compatible sources and regenerate to resume using the same rows. Test upgrades on SQLite and PostgreSQL with isolated data, including idempotent replay and failed transactions.

## Rebuild conflicted outputs

Resolve module manifests, dependency inputs, the generator, hand-written migrations and module-owned `schema/` and `proto/` sources first. Include `cloud.rpc` fragments and the service template. A field number collision or a different table identity needs a source decision before regeneration.

```sh
go tool clara-modules plan
go tool clara-modules generate --force
git status --short --untracked-files=all
```

The forced pass clears generated Ent clients and schema adapters under `ent/cloud/` and `ent/code/`, Go Protobuf and Connect files in `internal/rpc/`, TypeScript clients in `web/src/rpc/`, `docs/api.http` and `internal/swagger/docs/api.swagger.json`. It recognizes generator headers even after an opening Git conflict marker. Removed entities and methods leave no stale generated code. Changes made directly to generated files are discarded. If a generator returns an error, the tool restores the previous client and API document files. Bindings, dependency files and the final `go mod tidy` are separate steps.

This command makes no database changes and leaves the Git index untouched. Inspect generated additions and deletions, run ordinary `go tool clara-modules generate` again and check for drift. During a merge, mark the reviewed paths resolved in Git, including deleted paths. Verify the fork's behavior against the merged contracts.

## Merge upstream changes

Use the [`$clara-custom` skill](../.agents/skills/clara-custom/SKILL.md). Compare the revision actually integrated with the proposed target, especially after a squash or manual port. Check direct edits, watched paths, deletions and renames even when Git reports a clean merge. Resolve handwritten definitions first, regenerate and verify both the fork's business behavior and upstream fixes. Review any incompatible behavior separately.
