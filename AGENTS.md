# Repository Guidelines

## Scope of changes

Unless the user explicitly limits the scope, apply feature changes to every implementation in the project, even when the example shows only one client. Check Clara Cloud (server and WebUI), Clara Code (CLI, TUI, and ACP), the device agent, and shared packages. Keep behavior and contracts consistent while adapting the interface to each client. Verify each affected path and update the relevant tests and documentation in the same change.

## Project structure

- The root Go module is `clara`. `cmd/clara-cloud/`, `cmd/clara-code/`, and `cmd/device-agent/` are independent process entry points. Application packages live directly under `internal/` by responsibility. Cloud uses packages such as `internal/agent/`, `internal/server/`, and `internal/store/cloud/`. Code uses packages such as `internal/cli/`, `internal/coding/`, and `internal/store/code/`.
- The tray connector in `internal/deviceagent/` connects back to Cloud and serves native filesystem and shell requests for Cloud Agents. Build its standalone desktop packages with `sh scripts/build-device-agent.sh`. The device protocol and ACP extension types live in `pkg/appwire/`.
- The shared Agent runtime, model protocols, reusable tools, and Code ACP extension types live in `pkg/core/`, `pkg/model/`, `pkg/tool/`, and `pkg/appwire/`. Keep product-specific policies and storage in the product's internal packages. `pkg/go-bash/` contains the Cloud shell implementation.
- RPC contracts live in `proto/cloud/v1/`, with generated code in `internal/rpc/` and `web/src/rpc/`. Cloud and Code use separate Ent clients under `ent/cloud/` and `ent/code/`. Edit the `schema/` directory for the corresponding client. Cloud's storage layer lives in `internal/store/cloud/`, and Code's session storage lives in `internal/store/code/`.
- Keep only the React bootstrap and environment declarations at the top level of `web/src/`. Put application assembly, routing, the workspace shell, global styles, and PWA integration in `app/`. Static assets live in `web/public/`. The Cloud binary embeds the Vite build output in `web/dist/`.
- Organize pages by feature in `web/src/features/`. Keep components, hooks, helpers, and styles beside the feature or section that owns them. Pages compose sections. Split independent UI, state, and data operations by responsibility. Keep state shared by several views at their common owner.
- Keep reusable business components with their owning feature. Put general controls in `shared/ui/`, transport in `shared/api/`, and general utilities in `shared/lib/`. Import directly from the owning module. When moving an entry point or lazy import, update its build and PWA references in the same change.

## Build and local development

Use Go 1.27.4, Bun, and `protoc`. Run `sh scripts/verify-go-modules.sh` to download dependencies and verify the module cache.

- `(cd web && bun install --frozen-lockfile)` installs the frontend dependencies from the lockfile.
- `go generate ./cmd/clara-cloud` generates Go Protobuf and Connect code and API documentation. `(cd web && bun run generate:rpc)` generates TypeScript alone. The frontend `dev` and `build` commands run it automatically.
- `go generate ./...` generates RPC, Ent, and web assets. Run `go generate ./ent` to regenerate both Ent clients.
- Follow the [Cloud setup guide](docs/cloud/README.md) before first startup. Run `go run ./cmd/clara-cloud keygen` to generate keys and `go run ./cmd/clara-cloud server` to start the service. Pass `--demo` to `server` for the deterministic test model.
- `(cd web && bun run dev)` starts Vite and proxies to the local Go service. Run `(cd web && bun run build)` before `go build -o clara-cloud ./cmd/clara-cloud` to embed the WebUI. Build the standalone CLI with `go build -o clara-code ./cmd/clara-code`, or try it with `go run ./cmd/clara-code --demo`.

## Code style

Before adding or changing the web UI, read [DESIGN.md](DESIGN.md) and follow its layout, component, motion, and interaction guidance.

Use English for source comments, repository documentation, and server-owned messages. Keep Chinese interface text in the WebUI. Return stable error codes or reason identifiers for the WebUI to localize.

Format Go with `gofmt` and tabs. Use two-space indentation for frontend code, `PascalCase` for component names, and lowercase hyphenated file names such as `form-controls.tsx`. To change an RPC or Ent entity, edit the corresponding `.proto` or Ent schema and regenerate. Application queries must work with both SQLite and PostgreSQL. Check Go with `go vet ./...`. RPC generation checks the Protobuf definitions with `protoc --fatal_warnings`.

## Limits and completeness

- Do not introduce implicit limits on counts, size, duration, calls, or results. Document the reason, unit, scope, configuration source, and observable behavior of any limit you add or change.
- If work can be paged, streamed, batched, or resumed, keep the full input and results accessible without a cumulative cap. Batch size, concurrency, cache eviction, and display length must not silently change the result.
- Put deployment-wide processing limits in System → Processing limits. Give each category its own settings card. Put provider-specific limits in a separate Processing limits section on each tool channel and model-specific limits on each managed model. Use shared defaults with explicit overrides and explain the scope in the setting name tooltip. Apply the same file-type size setting to upload, storage, and reading. Pass effective values into shared tools from the host. Never silently clamp them or fall back to a smaller constant downstream. Document and verify any fixed protocol or resource constraint.
- Preserve attachment references for on-demand reading. Report actual coverage, omissions, reasons, and continuation information to the Agent. Notify the user only when the result is affected. Never report partial work as complete or replay side effects to recover output.
- Test both sides of changed boundaries, inheritance and reset, multi-batch completeness, cancellation, and recovery as applicable. Update tool descriptions and documentation in the same change.

## Testing

Go tests use the standard library's `testing` package. Place tests beside their implementation, in `*_test.go` files with `TestXxx` functions. Run `go test ./...`, and run `go test -race ./...` for changes involving concurrency. There is no coverage threshold. Cover key paths and regressions when changing behavior.

Run `sh scripts/check-code.sh` for the CLI and shared Go packages. For terminal changes, run the platform PTY or tmux tests. Use local deterministic model and HTTP fixtures for protocol and tool tests.

For Web changes, run `(cd web && bun run build)` for type checking and bundling. Use the following browser checks in place of automated Web tests.

- Whoever changes a page must open it in a browser, capture the changed area, and personally inspect the screenshot. For interaction changes, operate the affected flow and inspect screenshots of its key states. For shared components, check the affected uses and viewport sizes as described in [DESIGN.md](DESIGN.md).
- Screenshots are for immediate inspection only. Keep them out of the project, including ignored directories, commits, and pull requests. View them in memory when possible. If a file is needed, use a temporary directory outside the project and remove it after inspection.
- Use a separate temporary data directory if starting the backend. Start with `go run ./cmd/clara-cloud server --demo` when a model reply is needed.

## Commits and pull requests

Keep commit titles brief and start with a verb, as in `Fix status updates when resuming a conversation`. Explain the reason for the change and the verification in the pull request. Link any related issue. Exclude local artifacts such as `.env`, `data/`, and `test-results/` from commits.
