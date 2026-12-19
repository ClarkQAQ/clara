# Developing Clara Cloud

Build from the repository root with Go 1.27.4, Bun, and `protoc`. Follow the [local setup guide](README.md#local-setup) before running the service.

The service entry point is `cmd/clara-cloud`. Server code lives in `internal/server`, and `web` contains the React application. Both Cloud and Code use the shared Go packages under `pkg`.

The repository maintains the Cloud shell sandbox in `pkg/go-bash`. The verification script downloads dependencies and uses a temporary module manifest to invoke `go mod verify` with the downloaded names of replacement modules. Running `go mod verify` directly triggers a [known Go verification issue for short module paths](https://github.com/golang/go/issues/49118).

## Verification

```sh
go generate ./...
go build ./...
go test ./...
go test -race ./...
go vet ./...
protoc --proto_path=proto --fatal_warnings --descriptor_set_out=/dev/null proto/cloud/v1/*.proto
(cd web && bun run build)
```

Go tests use local Telegram MTProto, SSH/SFTP, S3-compatible HTTP, and model relay fixtures. Production credentials are unnecessary.

The Web build checks types and bundles the application. Whoever changes a page must open the affected area in a browser and inspect a screenshot of it. For interaction changes, exercise the affected flow and inspect screenshots of its key states. Keep screenshots outside the project and discard them after viewing. Follow the [interaction checks in DESIGN.md](../../DESIGN.md#narrow-screens-and-interaction-checks) for relevant scenarios and viewports. Start the service with a temporary data directory. Use `go run ./cmd/clara-cloud server --demo` when checking model interactions.

For avatar changes, open `/debug/clara-face` on the running Cloud or Vite server to check the affected expressions, run states, typing responses, sizes, or reduced motion. The preview is available without signing in.

### Verify interactive replies

In an ordinary chat on the demo server, send `UI_TEST` for a dashboard and form, `HTML_TEST` for a streamed animation, or `HTML_CODE_TEST` for a manual example. Use the Go-served web build to check the preview page at `/api/html-preview` with production response headers. Pause the animation, expand it, switch to code, and return to the preview. The animation should stay paused until you resume or rerun it.

Send `HTML_FILE_TEST` with Plan Mode off or in the personal Agent's web chat to create and send an HTML file. In ordinary chats the reply includes an attachment link. Pause the preview and follow the link to verify that the same page expands. Open the filename to check the library viewer and its source editor.

### Verify the Ent persistence layer

Ent schemas live in `internal/db/ent/schema/`. Run `go generate ./internal/db/ent` to generate with the pinned `go tool ent`. This works offline after the Go dependency cache is populated, without scripts, the Atlas CLI, or hosted services.

The `go test -v ./internal/db/entstore` command uses temporary SQLite by default. To run the PostgreSQL cases, set `TEST_POSTGRES_DSN` to a local database dedicated to testing. The test user must be able to create schemas. Tests create and remove a separate temporary schema and explicitly skip PostgreSQL if the DSN is missing. To verify a migrated data directory, stop its service, complete SQLite checkpointing, set `CLARA_MIGRATED_SNAPSHOT` to the directory, and run `go test ./internal/db/entstore -run TestMigratedSnapshot`. The test modifies only a copy and starts no background work.

### Add a database migration

For an additive schema change, edit the Ent schema and regenerate the client. For example, a release that adds an optional conversation label could add this field to `Conversation.Fields` in `internal/db/ent/schema/conversations.go`.

```go
field.String("display_label").Optional().Nillable(),
```

Run `go generate ./internal/db/ent`. The server's existing Ent initialization creates the nullable column on SQLite and PostgreSQL. Existing rows start with a null label. Verify both a new installation and an existing database with conversation rows before releasing the change.

If existing conversations must instead inherit their title as the initial label, include a separate migration for that release. Run it with the service stopped after initializing the target schema. The transaction below uses the generated `conversation` predicates and can be retried because it only fills null labels.

```go
func backfillDisplayLabels(ctx context.Context, store *entstore.Store) error {
	return store.Write(ctx, func(tx *ent.Tx) error {
		rows, err := tx.Conversation.Query().
			Where(conversation.DisplayLabelIsNil(), conversation.TitleNEQ("")).
			Select(conversation.FieldID, conversation.FieldTitle).All(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if err := tx.Conversation.UpdateOneID(row.ID).SetDisplayLabel(row.Title).Exec(ctx); err != nil {
				return err
			}
		}
		return nil
	})
}
```

Document the affected data and the command in the release notes. Test the data step twice on a disposable copy and verify previously set labels are preserved.
