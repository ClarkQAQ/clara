# Repository Guidelines

## Project structure

- The root Go module is `clara`. `cmd/clara-cloud/`, `cmd/clara-code/`, and `cmd/device-agent/` are independent process entry points. Application packages live directly under `internal/` by responsibility. Cloud uses packages such as `internal/agent/`, `internal/server/`, and `internal/db/`. Code uses packages such as `internal/cli/`, `internal/coding/`, and `internal/session/`.
- The tray connector in `internal/deviceagent/` connects back to Cloud and serves native filesystem and shell requests for Cloud Agents. Build its standalone desktop packages with `sh scripts/build-device-agent.sh`. The device protocol and ACP extension types live in `pkg/appwire/`.
- The shared Agent runtime, model protocols, reusable tools, and Code ACP extension types live in `pkg/core/`, `pkg/model/`, `pkg/tool/`, and `pkg/appwire/`. Keep product-specific policies and storage in the product's internal packages. `pkg/go-bash/` contains the Cloud shell implementation.
- RPC contracts live in `proto/cloud/v1/`, with generated code in `internal/rpc/` and `web/src/rpc/`. Cloud's Ent schemas and generated code live under `internal/db/ent/`. Code's session Ent schemas and generated code live under `internal/session/internal/ent/`.
- React and TypeScript sources and styles live in `web/src/`. Static assets live in `web/public/`. The Cloud binary embeds the Vite build output in `web/dist/`.

## Build and local development

Use Go 1.27.4, Bun, and `protoc`. Run `sh scripts/verify-go-modules.sh` to download dependencies and verify the module cache.

- `(cd web && bun install --frozen-lockfile)` installs the frontend dependencies from the lockfile.
- `go generate ./cmd/clara-cloud` generates Go Protobuf and Connect code and API documentation. `(cd web && bun run generate:rpc)` generates TypeScript alone. The frontend `dev` and `build` commands run it automatically.
- `go generate ./...` generates RPC, Ent, and web assets. Generate each Ent package with `go generate ./internal/db/ent` for Cloud or `go generate ./internal/session/internal/ent` for Code.
- Follow the [Cloud setup guide](docs/cloud/README.md) before first startup. Run `go run ./cmd/clara-cloud keygen` to generate keys and `go run ./cmd/clara-cloud server` to start the service. Pass `--demo` to `server` for the deterministic test model.
- `(cd web && bun run dev)` starts Vite and proxies to the local Go service. Run `(cd web && bun run build)` before `go build -o clara-cloud ./cmd/clara-cloud` to embed the WebUI. Build the standalone CLI with `go build -o clara-code ./cmd/clara-code`, or try it with `go run ./cmd/clara-code --demo`.

## Code style

Before adding or changing the web UI, read [DESIGN.md](DESIGN.md) and follow its layout, component, motion, and interaction testing guidance.

Use English for source comments, repository documentation, and server-owned messages. Keep Chinese interface text in the WebUI. Return stable error codes or reason identifiers for the WebUI to localize.

Format Go with `gofmt` and tabs. Use two-space indentation for frontend code, `PascalCase` for component names, and lowercase hyphenated file names such as `form-controls.tsx`. To change an RPC or Ent entity, edit the corresponding `.proto` or Ent schema and regenerate. Application queries must work with both SQLite and PostgreSQL. Check Go with `go vet ./...`. RPC generation checks the Protobuf definitions with `protoc --fatal_warnings`.

## Testing

Go tests use the standard library's `testing` package. Place tests beside their implementation, in `*_test.go` files with `TestXxx` functions. Run `go test ./...`, and run `go test -race ./...` for changes involving concurrency. There is no coverage threshold. Cover key paths and regressions when changing behavior.

Run `sh scripts/check-code.sh` for the CLI and shared Go packages. For terminal changes, run the platform PTY or tmux tests. Use local deterministic model and HTTP fixtures for protocol and tool tests.

For new or changed frontend features, run `(cd web && bun run build && bun test)` and verify the affected flows and regressions in a browser as directed by [DESIGN.md](DESIGN.md). Choose browsers and viewports relevant to the change. Use a separate temporary data directory if starting the backend. Start with `go run ./cmd/clara-cloud server --demo` when a model reply is needed.

## Commits and pull requests

Keep commit titles brief and start with a verb, as in `Fix status updates when resuming a conversation`. Explain the reason for the change and the verification in the pull request. Link any related issue and attach screenshots for UI changes. Exclude local artifacts such as `.env`, `data/`, and `test-results/` from commits.
