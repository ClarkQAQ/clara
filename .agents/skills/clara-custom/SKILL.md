---
name: clara-custom
description: Customize a Clara fork under custom/, override an extension or take over a module, preview or integrate upstream changes, and rebuild conflicted Ent and Protobuf outputs. Use for downstream development and upgrades in a Clara checkout.
---

# Customize a Clara fork

Read the checkout's [AGENTS.md](../../../AGENTS.md) and [module guide](../../../docs/modules.md). Inspect the local branch, staged and unstaged diffs, and untracked files. Keep unrelated work intact. Run commands from this checkout's root unless a command specifies another directory.

## Customize the fork

Use this path for a feature or behavior change. Upstream integration is a separate operation.

1. Trace the existing behavior from its UI, RPC or command through the service and store. Inspect the owning manifest, current providers and consumers with `go tool clara-modules plan`. Identify observable acceptance criteria.
2. Prefer a typed extension in `custom/<name>/`. Add a provider for a new slot or use `replace: true` for an existing default. For one original CloudService method, [embed the selected handler](../../../docs/modules.md#extend-the-original-cloudservice) and override that method.
3. For a [whole-module takeover](../../../docs/modules.md#take-over-a-shared-module), keep the ID, set `replaces` to the built-in directory and supply all contracts the fork needs. Keep real implementations and tests together. If a direct upstream edit is necessary, minimize it, record why, and use `tracks` for extra paths that need review during upgrades.
4. Import Go packages through `clara/internal/selected/<id>/…` and cross-module Web code through `@clara/<id>/web/…`. Use relative imports within a module's Web code. Keep dependencies, routes, handlers, schema and protocols with their owner. Run `go tool clara-modules sync` for new imports or exports and `go tool clara-modules generate` for changes to composition or contracts. Continue to verification.

## Reduce the maintained diff

- Compare each copied module against its upstream owner. Move isolated differences into `custom/` and remove a takeover only after verifying every downstream behavior it provided.
- For [shared contracts](../../../docs/modules.md#extend-shared-contracts), first check the owner's open message markers and `schemaExtensions`. Keep deployed names, wire numbers, column identities and defaults. Move additive fields to `protoFields` and Ent contribution functions. Resolve source conflicts before rebuilding generated files.
- For [record features](../../../docs/modules.md#add-a-business-record), use `WriteScoped` for business and file changes in one transaction. Recheck grants and receipts there. Stage with the store’s `StageContent` before the transaction. Resolve `DownloadContent` with the authorized client and use `ServeAttachment` after the transaction. Use `sharing.targets` for stored resources and `chat.contexts` for private detail conversations. Use `chat.recordLinks` for legacy identities, receipt encoding, transactional links and extra picker matches. Test current-record filtering, optional ordinary chats, drafts, queue withdrawal, retries and permission loss.
- Check [host extension points](../../../docs/modules.md#extend-cloud-and-web-assembly) before editing the server, application shell, tool timeline, upload transport or brand files. Keep deployment-specific decisions inside the fork. Prefer `settings.uploadIdleDefault` for a fixed upload default. Reserve timeout callbacks for route-specific changes and `storage.legacyHeartbeat` for old clients.
- Exercise the old database, module removal, an intervening upgrade and reinstallation on isolated data. Verify that generated output is stable, original data is readable and unaffected upstream fixes are inherited. Report any remaining copied or directly edited sources and why they are still needed.

## Preview an upstream revision

Use local refs and inspect `git remote -v`. Identify the actual last integrated upstream commit from merge parents, recorded revisions or port notes. A squash or manual port can leave the merge base older. If a comparison uses an inferred baseline, label it provisional. Set `integrated` and `target` to the chosen revisions.

```sh
git diff --name-status -M "$integrated" "$target"
git diff --name-status -M "$integrated" HEAD
go tool clara-modules review "$integrated" "$target"
go tool clara-modules plan
```

Review both sides of moves, deletions, direct edits, tracked paths and full replacements. Check callers, migrations, field numbers, public types and tests even when Git would merge cleanly. For a preview, report the revisions, uncertainties and affected behavior here. Leave files, refs and index unchanged.

## Integrate upstream when requested

- Start with the preview. Resume an existing merge in place. For a new requested merge use `git merge --no-ff --no-commit "$target"` unless the user chose another strategy. Preserve unrelated work and index entries.
- Inspect `git diff --name-only --diff-filter=U` and available `git show :1:path`, `:2:path` and `:3:path` inputs. Infer downstream intent from tests and code. Adapt compatible changes automatically, preserving that intent and incorporating upstream fixes. Port relevant fixes from replaced modules into the selected implementations.
- Resolve handwritten inputs first. Include the module tool, manifests, dependency declarations, lockfile changes, Ent schemas and migrations, `.proto` files, `cloud.rpc` fragments and template. Pair method changes with their `cloud.methods` providers. Preserve persisted identities, wire numbers and streaming directions. Recheck `go tool clara-modules plan`.
- Rebuild generated outputs from the merged inputs. If Buf or the generated Web manifest needs repair, run `go tool clara-modules sync` and install dependencies in `web/`. Run `go tool clara-modules generate --force` for stale or conflicted generated clients. Do not hand-merge generated code. The [rebuild guide](../../../docs/modules.md#rebuild-conflicted-outputs) describes what gets replaced. Inspect changed, removed and untracked outputs, run ordinary generation again and verify stability. Mark only reviewed merge conflicts resolved. The generator leaves the Git index unchanged.

## Verify and report

Exercise the downstream behavior and absorbed upstream fixes. Check the selected graph with `go list -deps ./cmd/clara-cloud` and `go list -deps ./cmd/clara-code` as applicable. Confirm that replaced built-ins are absent and test a page, method or tool that distinguishes the fork. Use `go tool clara-modules packages` to locate selected test targets. Repository-wide Go commands may still inspect inactive source directories.

Follow the checkout's test and build guidance. Cover SQLite and PostgreSQL when storage changes, including reuse of existing data after reinstall. For Web changes inspect the actual flow in a browser. Check `git diff --check`, `git diff --cached --check` and remaining unmerged paths.

Report test evidence and items needing review by module. For upgrades include the integrated and target commits, HEAD, merge base, preserved behavior, fixes adopted or omitted, automatic adaptations and unresolved decisions. Ask only about business choices that remain ambiguous after independent work. Leave commits and publication to explicit instructions.
