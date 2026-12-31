# Repository Guidelines

## Scope of changes

Unless the user explicitly limits the scope, apply feature changes to every implementation in the project, even when the example shows only one client. Check Clara Cloud (server and WebUI), Clara Code (CLI, TUI, ACP, and foreground device mode), and shared packages. Keep behavior and contracts consistent while adapting the interface to each client. Verify each affected path and update the relevant tests and documentation in the same change.

## Project structure

- The Go module is `clara`. `cmd/clara-cloud/`, `cmd/clara-code/` and `cmd/clara-container/` are separate process entry points. Put built-in business logic and its tests in `modules/<id>/`. Forks use `custom/<id>/` with the same manifest and layout. See [source modules](docs/modules.md) and the [Clara customization skill](.agents/skills/clara-custom/SKILL.md).
- Refer to module packages by ID using `clara/internal/selected/<id>/<package>` in Go and `@clara/<id>/web/…` across Web modules. Use relative Web imports inside a feature. Regenerate bindings with `go tool clara-modules sync` after adding package references or changing exports. Keep implementations in the source modules.
- Keep each feature's implementation under its owner. Use `cloud/` for services, `cloud/api/` for methods of the original CloudService, `cloud/rpc/` for independent RPC services, `agent/` for Cloud tools and `code/` for Clara Code. Application wiring, HTTP transport, transactions and configuration live in `cmd/` and `internal/`. Keep the shared runtime, model protocols, reusable tools and wire types in `pkg/core/`, `pkg/model/`, `pkg/tool/` and `pkg/appwire/`.
- Clara Code shares one Cloud login across processes through `modules/devices/code/`. Only `clara-code device` starts the foreground connector that serves native filesystem and shell requests for Cloud Agents. Cloud file access lives in `modules/storage/cloud/agentfs/`.
- Edit `proto/cloud/v1/` and `schema/cloud/` or `schema/code/` under the owning module. For the original CloudService, edit the module’s `proto/cloud/v1/cloud.rpc` and declare its `cloud.methods` handler in `module.json`. Keep the original wire paths, table identities and migration behavior. Generated clients live in `internal/rpc/`, `web/src/rpc/`, `ent/cloud/` and `ent/code/`. The shared Cloud store lives in `internal/store/cloud/` and Code's session store in `modules/coding/code/store/`.
- Keep only the React bootstrap and environment declarations at the top level of `web/src/`. Put application assembly, routing, the workspace shell, global styles, and PWA integration in `app/`. Static assets live in `web/public/`. The Cloud binary embeds the Vite build output in `web/dist/`.
- Place pages in the owning module’s `web/` directory. Keep components, hooks, helpers, and styles beside the feature or section that owns them. Pages compose sections. Split independent UI, state, and data operations by responsibility. Keep state shared by several views at their common owner.
- Keep reusable business components with their owning feature. Put general controls in `shared/ui/`, transport in `shared/api/`, and general utilities in `shared/lib/`. Import directly from the owning module. When moving an entry point or lazy import, update its build and PWA references in the same change.

## Build and local development

Use Bun and a Go toolchain that satisfies `go.mod`. Keep the default toolchain when compatible. Reuse the same `GOCACHE` and build flags across comparable runs. Avoid overriding `GOTOOLCHAIN` or toggling `-trimpath` between checks. Run `sh scripts/verify-go-modules.sh` to download dependencies and verify the module cache.

- `(cd web && bun install --frozen-lockfile)` installs the frontend dependencies and the pinned Buf CLI for RPC generation.
- Run `go tool clara-modules plan` to inspect dependencies and providers. Run `go tool clara-modules generate` after changing manifests, dependencies, schemas or contracts. Resolve hand-written inputs before using `go tool clara-modules generate --force` for conflicted Ent and RPC outputs. Include generated outputs in the same change.
- `go generate ./cmd/clara-cloud` generates Go Protobuf and Connect code and API documentation. `(cd web && bun run generate:rpc)` generates TypeScript alone. The frontend `dev` and `build` commands run it automatically.
- `go generate ./...` generates RPC, Ent, and web assets. Run `go generate ./ent` to regenerate both Ent clients.
- Follow the [Cloud setup guide](docs/cloud/README.md) before first startup. Run `go run ./cmd/clara-cloud keygen` to generate keys and `go run ./cmd/clara-cloud server` to start the service. Pass `--demo` to `server` for the deterministic test model.
- `(cd web && bun run dev)` starts Vite and proxies to the local Go service. Run `(cd web && bun run build)` before `go build -o clara-cloud ./cmd/clara-cloud` to embed the WebUI. Build the standalone CLI with `go build -o clara-code ./cmd/clara-code`, or try it with `go run ./cmd/clara-code --demo`.

## Code style

Before adding or changing the web UI, read [DESIGN.md](DESIGN.md) and follow its layout, component, motion, and interaction guidance.

Use English for source comments, repository documentation, and server-owned messages. Keep Chinese interface text in the WebUI. Return stable error codes or reason identifiers for the WebUI to localize.

Format Go with `gofmt` and tabs. Use two-space indentation for frontend code, `PascalCase` for component names, and lowercase hyphenated file names such as `form-controls.tsx`. To change an RPC or Ent entity, edit the corresponding `.proto` or Ent schema and regenerate. Application queries must work with both SQLite and PostgreSQL. Both RPC generation commands run `buf lint` before `buf generate`.

## Limits and completeness

- Do not introduce implicit limits on counts, size, duration, calls, or results. Document the reason, unit, scope, configuration source, and observable behavior of any limit you add or change.
- If work can be paged, streamed, batched, or resumed, keep the full input and results accessible without a cumulative cap. Batch size, concurrency, cache eviction, and display length must not silently change the result.
- Put deployment-wide processing limits in System → Processing limits. Give each category its own settings card. Put provider-specific limits in a separate Processing limits section on each tool channel and model-specific limits on each managed model. Use shared defaults with explicit overrides and explain the scope in the setting name tooltip. Apply the same file-type size setting to upload, storage, and reading. Pass effective values into shared tools from the host. Never silently clamp them or fall back to a smaller constant downstream. Document and verify any fixed protocol or resource constraint.
- Preserve attachment references for on-demand reading. Report actual coverage, omissions, reasons, and continuation information to the Agent. Notify the user only when the result is affected. Never report partial work as complete or replay side effects to recover output.
- Test both sides of changed boundaries, inheritance and reset, multi-batch completeness, cancellation, and recovery as applicable. Update tool descriptions and documentation in the same change.

## Testing

- Run Go checks from the root of the assigned checkout and Web checks in its `web/` directory. Do not copy the repository into temporary directories, create extra worktrees, or use sibling projects for routine verification. Isolate test data with `t.TempDir()` or a temporary data directory.
- For documentation-only edits, check the diff and affected links or commands. For Go changes, start with the affected packages and specific tests. Run `go test` and `go vet` on those packages, adding `go test -race` for concurrency changes.
- Reserve `go test ./...` and `go vet ./...` for changes with repository-wide impact or explicit requests. Use `go test -race ./...` for cross-cutting concurrency changes or when requested. Run each applicable suite once at final verification. Repeat only checks affected by a subsequent change or needed to investigate a failure.
- For CLI and shared Go changes, run `sh scripts/check-code.sh` once. It already runs tests, race checks, vet, lint, and builds for its targets. Reuse those results. For terminal changes, run the platform PTY or tmux tests.

Go tests use the standard library's `testing` package. Place tests beside their implementation, in `*_test.go` files with `TestXxx` functions. Put Cloud RPC integration tests that import `clara/internal/server` in `internal/server/` under `package server_test`. This avoids rebuilding the server for `modules/agent/cloud` tests. Use local deterministic model and HTTP fixtures for protocol and tool tests. There is no coverage threshold. Cover key paths and regressions when changing behavior.

For Web changes, use Vite while iterating. Run `(cd web && bun run build)` once for type checking and bundling after the final Web change. Reuse that output for Go checks that embed the WebUI. Use the following browser checks in place of automated Web tests.

- Whoever changes a page must open it in a browser, capture the changed area, and personally inspect the screenshot. For interaction changes, operate the affected flow and inspect screenshots of its key states. For shared components, check the affected uses and viewport sizes as described in [DESIGN.md](DESIGN.md).
- Screenshots are for immediate inspection only. Keep them out of the project, including ignored directories, commits, and pull requests. View them in memory when possible. If a file is needed, use a temporary directory outside the project and remove it after inspection.
- Use a separate temporary data directory if starting the backend. Start with `go run ./cmd/clara-cloud server --demo` when a model reply is needed.

## Commits and pull requests

Keep commit titles brief and start with a verb, as in `Fix status updates when resuming a conversation`. Explain the reason for the change and the verification in the pull request. Link any related issue. Exclude local artifacts such as `.env`, `data/`, and `test-results/` from commits.
