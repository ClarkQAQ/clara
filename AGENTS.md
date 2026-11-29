# Repository Guidelines

## Project structure

- `main.go` is the Go service entry point. `internal/server/` handles HTTP and Connect RPC, `internal/agent/` manages conversations, and `internal/db/entstore/` manages the Ent database and transactions.
- `pkg/go-bash/` contains the go-bash implementation of the local shell sandbox.
- `proto/clara/v1/` defines the RPC contracts. Generated code lives in `internal/rpc/` and `web/src/rpc/`. `ent/schema/` defines entities, with generated code in `ent/`.
- React and TypeScript sources and styles live in `web/src/`. Static assets live in `web/public/`. The Go binary embeds the Vite build output in `web/dist/`.

## Build and local development

Use Go 1.27, Bun, and `protoc`. Run `sh scripts/verify-go-modules.sh` to download dependencies and verify the module cache. Clara Code and Gluglog use the Forgejo versions pinned in `go.mod`.

- `(cd web && bun install --frozen-lockfile)` installs the frontend dependencies from the lockfile.
- `go generate .` generates Go Protobuf and Connect code and API documentation. `(cd web && bun run generate:rpc)` generates TypeScript alone. The frontend `dev` and `build` commands run it automatically.
- `go generate ./...` generates Go RPC and Ent code and builds the web assets. Use `go generate ./ent` to generate Ent alone.
- Follow [README.md](README.md) to create local configuration from `.env.example` before first startup. Generate keys with `go run . keygen`. Start the service with `go run . server`. It listens on `127.0.0.1:8080` by default. Pass `--demo` to `server` for the deterministic test model.
- `(cd web && bun run dev)` starts the Vite development server and proxies to the local Go service by default. `go build -o clara-cloud .` builds the binary with embedded web assets.

## Code style

Before adding or changing the web UI, read [DESIGN.md](DESIGN.md) and follow its layout, component, motion, and interaction testing guidance.

Use English for source comments, repository documentation, and server-owned messages. Keep Chinese interface text in the WebUI. Return stable error codes or reason identifiers for the WebUI to localize.

Format Go with `gofmt` and tabs. Use two-space indentation for frontend code, `PascalCase` for component names, and lowercase hyphenated file names such as `form-controls.tsx`. To change an RPC or Ent entity, edit the corresponding `.proto` or Ent schema and regenerate. Application queries must work with both SQLite and PostgreSQL. Check Go with `go vet ./...`. RPC generation checks the Protobuf definitions with `protoc --fatal_warnings`.

## Testing

Go tests use the standard library's `testing` package. Place tests beside their implementation, in `*_test.go` files with `TestXxx` functions. Run `go test ./...`, and run `go test -race ./...` for changes involving concurrency. There is no coverage threshold. Cover key paths and regressions when changing behavior.

For new or changed frontend features, run `(cd web && bun run build && bun test)` and verify the affected flows and regressions in a browser as directed by [DESIGN.md](DESIGN.md). Choose browsers and viewports relevant to the change. Use a separate temporary data directory if starting the backend. Start with `go run . server --demo` when a model reply is needed.

## Commits and pull requests

Keep commit titles brief and start with a verb, as in `Fix status updates when resuming a conversation`. Explain the reason for the change and the verification in the pull request. Link any related issue and attach screenshots for UI changes. Exclude local artifacts such as `.env`, `data/`, and `test-results/` from commits.
