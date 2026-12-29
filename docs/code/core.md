# Embed the Clara agent runtime in Go

Cloud and Code share the agent loop, protocols and tool implementations under [pkg](../../pkg). The host supplies the model, filesystem, command runner, session store and authorization policy. The runtime originated in Yuzu `f4855d7` and retains `NewAgent`, `Generate`, `Stream`, `WithTools` and `PrepareStep`.

| To build | Start with |
| --- | --- |
| A single model call | [Basic example](../../examples/basic) or [streaming example](../../examples/streaming) |
| An agent that reads and edits files | [Assemble a host](#assembly-in-a-go-host) |
| A resumable conversation | [Sessions and recovery](#sessions-and-recovery) |
| A client for an editor or external server | [ACP and MCP](#acp-and-mcp) |

## Running a coding agent

From the repository root, run `go run ./examples/coding` for a deterministic exercise. It reproduces a failure in a temporary Go project, searches files, replaces a block of text and reruns the test. The terminal and web hosts also take `-demo`.

For a real provider, replace the sample values and choose one of the two hosts.

```sh
export CLARA_CORE_ENDPOINT='https://your-model-gateway.example/v1'
export CLARA_CORE_PROTOCOL='responses'
export CLARA_CORE_MODEL='your-model'
export CLARA_CORE_API_KEY='your-key'

go run ./examples/coding-agent -root /path/to/workspace -store .clara-core/sessions
go run ./examples/web -root /path/to/workspace -store .clara-core/sessions
```

- **Provider.** Choose `responses` or `completions`. The examples fall back from `CLARA_CORE_*` to matching `CLARY_*` variables. The [CLI configuration](configuration.md) is separate.
- **Workspace.** With `-root examples/web`, `/main.go` identifies `examples/web/main.go`. File tools use that namespace. The host sets the working directory for `shell`. Shell output can show host paths. Commands run with host-user permissions unless the host supplies a different runner or authorization callback.
- **Storage.** The examples create missing parents for `-store`. Reuse the directory and pass `-resume SESSION_ID` in the terminal or paste the ID into the web example.
- **Controls.** The terminal accepts `/plan`, `/agent`, `/cancel`, `/follow TEXT`, `/answer JSON`, `/goal TEXT`, `/pause`, `/resume` and `/wait`. Input during a turn steers it. The single-user web example listens on loopback and streams events over SSE.

## Assembly in a Go host

Use the Go version in [go.mod](../../go.mod) or newer. The import paths below use the repository's `clara` module. For development from another module, add the checkout to a Go workspace or use a local replacement after importing the relevant packages.

```sh
go mod edit -replace=clara=/absolute/path/to/clara
go mod tidy
```

Go only applies replacements in the main module or workspace. Check the repository's [replacement directives](../../go.mod) and include the ones needed by your host.

The following function wires a Responses provider to a confined local filesystem. Share one `Files` instance across reads and edits so they use the same path rules.

```go
package example

import (
	"context"

	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model/provider"
	"clara/pkg/tool"
	"clara/pkg/tool/fs/local"
)

func Inspect(ctx context.Context, endpoint, apiKey, modelID, root string) (*core.AgentResult, error) {
	client, err := provider.New(provider.WithBaseURL(endpoint),
		provider.WithAPI(provider.APIResponses), provider.WithAPIKey(apiKey))
	if err != nil {
		return nil, err
	}
	model, err := client.LanguageModel(ctx, modelID)
	if err != nil {
		return nil, err
	}
	workspace, err := local.New(root)
	if err != nil {
		return nil, err
	}
	files := tool.NewFiles(workspace)
	agent := core.NewAgent(model,
		core.WithTools(files.Read(), files.Grep(), files.Edit()),
		core.WithPrepareStep(prompt.Prepare(prompt.Config{Mode: prompt.Execute}, nil)),
	)
	return agent.Generate(ctx, core.AgentCall{Prompt: "Find and correct a typo in README.md."})
}
```

Use `Generate` for one result or `Stream` for incremental callbacks. `PrepareStep` can change the provider, context and tools at each step. Implement `model.AgentTool` directly or build one with `model.NewAgentTool` or `tool.Func`. `WithMaxSteps(n)` specifies a model request budget. Zero leaves the loop running until completion, a stop condition or cancellation.

## Sessions and recovery

| Operation | API |
| --- | --- |
| Create or reopen | `core.NewSession` or `core.OpenSession` with a store |
| Run work | `Session.Start`, then `Run.Wait` or `Run.Cancel` |
| Deliver input | `Run.Steer` for the current run, `Run.FollowUp` for subsequent work |
| Read pending submissions and inputs returned by Stop | `Session.InputQueue()` |
| Withdraw an input or claim a returned draft | `Session.Withdraw(ctx, id, version)` |
| Replay events | `Session.NextEvent` from a sequence number. An expired cursor returns `GapError` with the earliest available sequence. |

Sessions start in memory. Supply `core.Blobs` for file persistence. The examples write checkpoints through a confined local filesystem. The built-in stores impose no fixed checkpoint size or session count. Implement `Blobs.Read` with a zero limit for the entire file and a positive limit for a byte prefix. A shared store detects version conflicts. Provide mutual exclusion in the store for cross-process access. Treat IDs as opaque. New IDs from `clara/pkg/util/id` use TypeID with a 26-character UUIDv7 suffix. Older sessions keep their IDs.

The replay cache evicts older events after 4,096 entries or 4 MiB of payloads while always keeping the newest event intact. After a `GapError`, recover durable history from the session and request events from `Earliest - 1`.

A session gives each queued input a stable ID and sequence. Queue mutations advance the queue version. The next tool boundary consumes all steering in order. At a final answer, remaining submissions share one new turn ID in their original order. A successful checkpoint emits `input.delivered` with the submitted IDs. A stale withdrawal fails with `errs.ErrConflict`. `Run.Cancel` returns undelivered inputs to `InputQueue().Returned`. Interrupted sessions keep pending inputs separate from history until the next submission or script resume.

### Declaring local tools

Use [`tool.Func`](../../examples/custom-tool/main.go) for a typed handler, or `tool.FuncWithCall` when the handler also needs the call ID. Both validate the arguments before invoking the handler. An explicit `Definition.InputSchema` takes precedence over the inferred schema. Use field tags such as `description`, `enum`, `minimum`, `maximum`, `minLength`, `maxLength`, `minItems` and `maxItems` to describe the accepted values. Put related-field rules in the declaration and check them before performing the operation.

`Definition.OutputSchema` describes the value received by a script. Use `tool.TextSchema()` for plain text, `tool.ResultSchema[T]()` for the JSON representation of a Go type and `tool.UnionSchema(...)` for alternative results. For recursive types and custom JSON encodings, provide an explicit schema. Set `Result.ScriptValue` when the script needs a different value from the displayed text. SDK clients can inspect `model.FunctionTool.OutputSchema` on the local catalog. The provider request omits this field.

### Question tools

Register `tool.QuestionTools()` and call `tool.BindQuestions(&call)` after installing host callbacks. Collect each completed step once with `tool.CollectQuestions(step.Messages)`. The collector reads nested receipts. Save the batch with the step for recovery. A synchronous question pauses the script until the answer arrives. An asynchronous question returns a posting receipt and lets the script continue.

Use item IDs as answer keys. For example, `/answer {"color":"Blue","style":"Custom"}` submits the oldest pending group. Build one message with `batch.Answer(answers)` and show quoted replies with `batch.Replies(answers).Display()`. If all items were skipped, close the group without calling the model. The examples restore pending groups from session history. Cloud and Code persist them with the turn.

## Code Mode and handoff

The SDK, Clara Code and Cloud use [Code Mode](../../pkg/codemode/README.md) by default. `Generate`, `Stream` and `Session` create the script runtime automatically. The main agent can call `read`, `view`, `shell`, `edit`, `write`, `codemode` and `handoff` directly when available. Scripts can call these file and command tools plus the host's other capabilities, including MCP, questions and [interactive terminals](terminals.md). Use `return await api()` to inspect the current catalog. A child spawned with `wait: true` or `once: true` and an object schema also gets a direct `reply` tool. A validated reply completes the child at the end of its tool round.

```js
const path = "notes.txt"
await tools.write({path, content: "Status pending\n"})
const change = await tools.edit({path, edits: [{oldText: "pending", newText: "ready"}]})
const check = await tools.shell({command: "cat notes.txt"})
return {change, text: check.output, exitCode: check.exitCode}
```

Text reads return the file contents. Edits match all replacements against the same original file. Scripts receive a success message from `edit` or `write`. Direct and nested edits retain `diff`, `patch` and `firstChangedLine` in their activity metadata. Writing creates or overwrites the file. The example assumes an empty workspace.

[Tool groups](tool-groups.md) classify the available tools for discovery and activity reporting. All groups are enabled. Use `core.ScriptDefinitions(items, handoff)` to inspect the provider declarations for a task's granted tools.

Register local capabilities with `core.WithTools`. `ActiveTools` selects names from this catalog before wrapping. An empty grant exposes no tools. A child granted only `reply` receives that single declaration. In the example above, `read` and `edit` are direct, while `grep` is available as `await tools.grep(args)` in `codemode`. `ToolChoice` selects a model-visible declaration. Selecting a script-only name fails before the model request. `core.HasToolCall` also matches nested receipts.

`core.WithProviderDefinedTools` accepts operations executed by the provider. For local handlers use `model.NewAgentTool` or `tool.Func`. Use `core.CodeModeDefinitions` to measure the visible catalog and `core.NestedMessages` to inspect host events. Only the script's selected output and diagnostics reach the model. `AgentStreamCall.CodeMode` supplies optional per-run state, subagent checkpoints and recovery callbacks.

For durable streams outside a session, persist each `Save` snapshot with its turn, supply it as `Pending` on recovery and reconcile in-flight calls through `Recover`. The session API handles checkpoints and provides `Session.ResumeScript` for reopening an interrupted turn. Recorded calls reuse their receipts. If a side effect cannot be confirmed, execution stops before repeating it. Only successful scripts commit `store` changes. Forks inherit the committed values at the branch point.

When requested, `handoff({text})` starts fresh model context in the same conversation after the current tool round. The next request keeps the system and developer instructions, uses the handoff text as the new starting point and includes subsequent input. If several handoffs succeed in one tool round, the last one supplies the new starting point. Subsequent compaction uses the same boundary. Earlier messages remain in the conversation for inspection.

## Prepare a request

1. Use `prompt.Base(config)` for the stable text and `prompt.Policy(config)` for the current fragments. Set `Identity`, `Subagent` and `Role` for the agent and supply the current `Mode`, `Approved` state and granted `Tools`. To render a single request without a journal, `prompt.Instructions` returns the base and a developer message containing the policy. A mode change adds a notice before the first affected input.
2. Load `prompt.LoadWindow(step.ContextState)`. Supply history, current fragments and base text to `Window.PrepareWithBase`. The `prompt.Prepare` helper takes the active catalog from `PrepareStepFunctionOptions.Tools` and implements this flow. For independently refreshed sources use `prompt.PrepareProviders` with `ContextProvider` version lookups.
3. Return prepared messages in `PrepareStepResult.Messages` and the marshalled candidate in `ContextState`. Use `History` only for durable replacement. Core validates and saves the complete JSON separately from messages before dispatch. Failure leaves the previous state intact. JSON `null` resets it. Read a copy with `Session.ContextState()`.
4. For queued input, capture opaque JSON through `AgentStreamCall.CaptureInput`. Convert `PrepareStepFunctionOptions.Inputs` to `prompt.InputSnapshot` entries for `Window.PrepareInputs`. Each entry identifies a zero-based boundary, optional role-scoped replacement kinds and changed fragments.

### Environment and compaction

The host supplies the environment. Omit unknown fields. Keep the date stable through the local day. Roots identify workspaces and `FileSystemAccess` describes the access the host enforces.

```go
environment := prompt.Environment{
    Cwd: "/work/repo", Shell: "bash",
    CurrentDate: "2026-11-09", Timezone: "Asia/Shanghai (UTC+08:00)",
    WorkspaceRoots: []string{"/work/repo"}, FileSystemAccess: "read_only",
}
fragments := append(prompt.Policy(config), environment.Fragments()...)
messages, next, err := window.Prepare(history, fragments)
```

`prompt.Prepare` and `prompt.PrepareProviders` enable [two-stage compaction](prompts.md#window-budgets-and-compaction) for the conversation. They use the model's declared window or 262,144 tokens. Create a prepare hook per conversation. Start with the shared policy to change one field.

```go
policy := prompt.DefaultCompactionPolicy()
policy.KeepRecentTokens = 24000
config.Compact = &prompt.Compactor{BudgetTokens: 128000, Policy: &policy}
prepare := prompt.Prepare(config, nil)
```

A custom host can call `Compactor.Prepare` with its assembled request, old window and prepared window. For lower-level control, `Compactor.FitStep` returns the replacement history, model limits and blocking compaction flag. Use `Compactor.Fit` for standalone rewrites. Both accept the raw token window, an optional serialized-byte budget and `Force` for manual compaction or recovery. Set `ActiveContextTokens` for a calibrated count. Set `PendingFrom` to the first unsent message. Its suffix counts toward the trigger and stays outside the summary.

Use `Compactor.Transcript` with `Window.Prefix` to restore historical context. `Assemble` and `AssembleCompacted` measure the rendered request and remap message boundaries. Return replacement history and context state together in `PrepareStepResult`. Use `Compactor.Checkpoint(next)` before dispatch and pass `Compactor.UsageRecorder(next)` as `RecordUsage`. Call `RestoreSummary(window)` on the next preparation to reuse work across turns. `prompt.Prepare` inherits the step retry count for summary requests unless `Compactor.MaxRetries` overrides it. Zero disables transport retries.

The [terminal](../../examples/coding-agent/main.go) and [web](../../examples/web/main.go) examples share the same [host](../../examples/internal/host/host.go) policy for foreground and child agents. Set `-context-window` to the raw model window in tokens (262144 when unknown). Use `-reserve-tokens`, `-background-tokens` and `-keep-recent-tokens` to override the SDK defaults. `-max-output-tokens` supplies the intended model limit for early truncation detection (zero when unknown). It leaves the provider's request parameters unchanged. `-context-bytes` optionally triggers blocking compaction on serialized request size. Zero disables this additional byte budget. See [how Clara builds requests](prompts.md).

## Stream results and recover from errors

Set `OnToolCall`, `OnToolOutput` and `OnToolResult` on `core.AgentCall` or `core.AgentStreamCall` to track execution. Session runs use the same callbacks. A nested call carries the current `ParentToolCallID` and a stable `ScriptID`. Group by the script ID across resumptions and scope provider call IDs to the current step.

Core consumes model output until the provider finishes, the run stops or an error occurs. It imposes no cumulative stream byte or part count limit.

With an output store, calls in a batch share `ToolLimits.OutputBytes` (512 KiB by default). Each share allows at least four bytes for one UTF-8 character. Independently paged results can use twice their share to include instructions and continuation details before Core pages them again. `read_output` keeps its original reference and absolute byte offset.

A command can emit UTF-8 chunks before it returns. Index each by call ID and byte offset. Different calls may emit concurrently. Keep the display stream separate from model messages. A script that returns just an exit code still produces its own command transcript. The host can read `tool.ShellOutputDetails(result.ClientMetadata)` and retrieve the stored bytes through the conversation's `core.OutputStore`. See [command history and terminal windows](terminals.md).

For a script result, `core.ScriptDetails(result.ClientMetadata)` exposes `OutputRef` and `OutputBytes` when the model receives a page or a token-limited preview. Read that reference through the same output store for the original text. Check `OutputIncomplete` before displaying it as complete. The script result and each command it ran have separate records.

Function tools accept JSON objects. On supported Responses models the custom Code Mode tool accepts JavaScript source. Structured previews require valid JSON and schema checks. Clara validates the result again at normal termination. Configure `RepairToolCall` or `RepairText` explicitly when needed.

`AgentStreamCall.MaxRetries` covers request and stream failures within a step. If you can retract partial output, set `OnStreamReset`. The callback runs after backoff just before a replacement request. Returning an error stops the run.

```go
var preview strings.Builder
call := core.AgentStreamCall{
    Prompt: "Summarize the changes", MaxRetries: new(3),
    OnTextDelta: func(_ string, delta string) error {
        _, err := preview.WriteString(delta)
        return err
    },
    OnStreamReset: func() error {
        preview.Reset()
        return nil
    },
}
```

Replay consumers should drop the failed attempt's text, reasoning and partial tool input at `model.stream_reset`. ACP can retry until it delivers text or reasoning. A provider-executed tool closes the retry window.

Set `PrepareStepResult.ContextWindow` to the model window in tokens to enable one compact-and-retry attempt per step. On a provider context rejection, Core calls `PrepareStep` again with `RecoverContext` set and the original step number. It omits the failed output and leaves completed tool calls in history. Return the compacted `History` to proceed. Declining the rewrite returns the original error. A failed rewrite preserves both the original rejection and the compaction error. Set `PrepareStepResult.Compacted` when the current generation already ran blocking compaction to prevent another attempt. Use `prompt.PendingInputCount(step)` to preserve the unsent batch across retries even after the input snapshots have been checkpointed. This retry is independent of the transport retry count. Hosts with a task mailbox can call `runtime.PrepareStep(fragments, history, window.Snapshot, step.RecoverContext)` to reuse reports already read by the rejected request and leave new mail queued for the next step.

For a length stop, Core compares output tokens with the requested `MaxOutputTokens`, falling back to `PrepareStepResult.MaxOutputTokens` when unset. Output below that limit qualifies for recovery. A zero-output response with input including cache reads at or above 99% of the window also qualifies. A completed response stays in history even when reported input exceeds the window. The next request uses the updated usage to check compaction before generation.

For total input, add `model.Usage.InputTokens` and `CacheReadTokens`. Check `CacheReadReported` to distinguish an explicit zero from missing data. Positive legacy counts remain usable. `PrepareStepResult.RecordUsage` can return an updated context checkpoint after successful generation. Core saves it before dispatching local tools. A recording or storage error stops the step without replaying it.

### Media

`tool.NewFiles(fs).All()` includes `view`. Register `files.View()` individually for a narrower grant. Configure image processing for `view` with `files.ImageOptions`. A scaled image reports its original and displayed dimensions and how to map pixel coordinates back to the source. Hosts should omit `view` when the model cannot accept images. A [Code Mode script](../../pkg/codemode/README.md#compare-images) can select several images for one model request.

For a tool that returns several pictures, use `model.NewImageResponse` for the first and append `model.FilePart` values to `AdditionalImages`. Core imposes no fixed tool input or media size limit. A positive `tool.Definition.OutputLimit` applies in bytes to each media item and to unpaged text when the host has no output store. An oversized item fails the call. `ToolResultOutputContentMedia.Parts()` returns the media in order.

To interleave text and images, supply one UTF-8 byte offset into `ToolResponse.Content` per image in `ImageOffsets`. Offsets start at zero and may repeat for adjacent images. `ToolResultOutputContentMedia.TextSegments()` returns the text before, between and after the media. Missing or invalid offsets place all text first. Responses carries the sequence in the function or custom tool output. Chat Completions sends a text tool acknowledgement and then the ordered content in a user message after all parallel tool replies.

Use `model.FilePart` and media tool results for bytes and MIME types. `ACPBinding.PrepareInput` can normalize new input, including image-only prompts. Reject unsupported new media and project historical media into text-only copies without mutating saved history. The host owns persistence and capability selection. Providers take output, reasoning, summary, verbosity and parallel-call options via `model.Call`.

## Native host paths

Choose `local.New(root)` to confine paths or `host.New(cwd)` for native absolute paths, `..` and `~/` under OS permissions. Reads and overwrites follow symlinks. Deletes and renames operate on links. The `write` tool creates parent directories and overwrites existing files. Customize rule lookup with `Files.InstructionsSource` and the starting ancestor with `fs.InstructionsFrom`.

### Read and edit files

The `files` namespace includes `mkdir`, `copy`, `move` and `remove` when granted. Use `mkdir({path})` for one new directory or `mkdir({path, parents: true})` to create missing ancestors and accept an existing directory. Both `copy` and `move` take `{from, to, overwrite?}`. The full path in `to` must be absent unless `overwrite: true` replaces a file with a file or a directory with an entire new tree. Existing children outside the source tree are removed. A same-filesystem rename can move a symlink. Copying and cross-machine transfers reject source symlinks. A cross-machine move verifies and publishes the copy before changing the source.

A versioned backend can pin the tree read by the transfer, validate it with `TransferOptions.CheckSource` and recheck it atomically in `RemoveSource`. For other cross-endpoint moves, Clara temporarily renames the source and calls `RemoveVerified` on each copied entry in child-first order. Implementations must reject mismatched files and nonempty directories. Native and SFTP files are checked through the same open handle before and after unlinking. Successful moves leave no temporary files. In case of a conflict or an uncertain result, inspect the paths in the error before retrying.

The local, host, memory, SFTP and desktop adapters read to EOF for `ReadFile` with a zero limit. A positive byte limit requests a prefix. `ReadAt` reads the requested byte range up to EOF. Literal replacement and copy use the complete file, subject to host storage settings. Directory copies traverse the full tree and reject symlinks. Direct `Walk` callers can set positive `MaxDepth` and `MaxEntries` values and check `Truncated`.

Share a `Files` instance across tools to retain project instruction state. Read with `{"path":"/main.go","offset":2,"limit":1}` for one line, or omit both selectors to start at the beginning. The file tools also accept local `file://` URLs. `read`, `view` and `edit` try alternate Unicode path spellings when the requested path is missing. Writes use the exact requested spelling. Text keeps its original line separators and omits the initial UTF-8 BOM. `read` returns only text. An image header produces a tool error directing the caller to `view`, including when reading at a byte offset. In scripts the text value excludes project instructions and continuation diagnostics. Continue with the indicated 1-based `offset` or a zero-based UTF-8 `byte_offset` for an oversized line. Use one position at a time. Zero selects the default position. A nonzero byte offset must point to the beginning of a UTF-8 character inside the file.

Line selections use JavaScript slice semantics for fractional indices and negative end positions. A text read can return the snapshot before an append. If the file shrinks or its timestamp changes at the same size, the tool retries once and reports a conflict if the file changes again.

Call `edit` with `{"path":"/main.go","edits":[{"oldText":"package old","newText":"package main"}]}`. An empty replacement deletes the match. Each nonempty target must uniquely identify a disjoint region of the same original file. Include surrounding context for repeated text. The whole batch fails without writing if any match is missing, ambiguous or overlapping, or if the result is unchanged.

Matching tries literal text first and checks uniqueness after Unicode compatibility normalization, punctuation folding and trimming trailing whitespace on each line. When a normalized match is needed, lines outside the selected regions keep their original text. Edits preserve the BOM and use the first LF or CRLF line ending throughout the file. Results include a numbered diff, unified patch and first changed line. Edits and writes to the same resolved path run serially within one process. After a conflict, read the current file and rebuild the replacements.

## File search contract

`glob` returns newline-separated paths, `grep` returns lines of the form `path:line:text`, and `list` returns tab-separated paths, kinds and byte sizes. These are strings. Check for empty-result messages, warnings and continuation instructions before interpreting a line as a path.

- **Patterns.** `glob` and `grep.include` share `*`, `?` and character classes. A whole `**` component spans zero or more directories. `*.go` matches at any depth. A slash makes a relative pattern start at `path` and a leading slash starts at the logical root. Invalid patterns fail. Brace expansion is unsupported. `grep.query` is a whitespace-preserving literal, case-insensitive by default.
- **Coverage.** Walk regular text files, skipping links, sockets, FIFOs, devices and binary content. `GlobDetailed` and `GrepDetailed` return entries and `SearchDiagnostics`. The compatibility wrappers return entries only. Follow the offset after each page of 500 files or 200 lines by default. Unreadable files and incomplete searches produce diagnostics. Traversal and file sizes have no default cap.
- **Filtering.** `Files.SearchSource` can provide a filtered filesystem. It receives `include_ignored`. Without a policy Core ignores no Git paths. Direct file reads and writes bypass search filtering. Invalid calls identify the tool, reason and allowed and required fields.
- **Time.** `stat.modified` uses RFC3339Nano with an offset or `Z`. Event and terminal JSON uses `time.Time`. PDF creation dates follow [ISO 32000-1 section 7.9.4](https://opensource.adobe.com/dc-acrobat-sdk-docs/standards/pdfstandards/pdf/PDF32000_2008.pdf).

## Background commands

`Commands.All()` registers only `shell` for a single blocking command. Scripts receive `output`, `exitCode`, `truncated` and an optional `fullOutputPath` for `read_output`. A nonzero exit is still a completed command. Standard input starts at EOF. The command collects stdout and stderr together, removes terminal escapes and reports a timeout with any available output. A local or connected device shell may finish before a background child closes its output. In this case Clara waits for the remaining output and includes the shell exit status if the wait times out.

When output exceeds the host's configured preview size in bytes, a direct call keeps the tail. Scripts receive the beginning and end plus a reference to recover the full output without repeating the command. If the host cannot store the output, Clara keeps it inline.

A successful plain `tool.TextResult` from a custom `tool.Shell` or `tool.ShellWithOptions` handler becomes a script result with exit code zero. Return `CommandResult.ShellResult` to supply an exit status and partial output. An execution error without a command result rejects the call. New results use `shell_output` for host metadata. `tool.ShellOutputDetails` also reads historical `bash_output` metadata. Updating a tool catalog does not rerun recorded commands.

Use [shared terminal windows](terminals.md) for persistent shells. A host can provide its own `tool.TerminalBackend` and checkpoint callback to `tool.NewTerminalManager`, then share the manager across agents and clients. Use `Restore` before accepting calls and `Close` when detaching. `Destroy` stops all windows.

For host-managed processes, create `commands := tool.NewCommands(runner)` and set `commands.Context` to the session lifetime. These Go methods run outside the model catalog. A `Commands` instance accepts up to 32 simultaneous starts and running processes. A further start returns a limit error. Each wait is capped at 30 seconds to return control while the process continues.

| Host operation | Behavior |
| --- | --- |
| `commands.Start(ctx, spec, wait)` | Starts a process and returns a `CommandOutput`. A nonpositive wait defaults to 5 seconds. `out.Terminal.ID` identifies a detached process. |
| `commands.Poll(ctx, id, input, wait)` | Writes nonempty input and reads unread output, including output retained after exit. A nonpositive wait defaults to 10 seconds. Canceling a wait leaves the process running. |
| `commands.Refresh(ctx)` | Updates `commands.Terminals()` and `OnChange`. Local and SSH runners implement `SnapshotProcess` to inspect output without consuming it. |
| `commands.Stop(ctx, id)` | Stops one process or all processes for an empty ID. |
| `commands.Close()` | Releases live processes. Saved sessions cannot restore a native process. |

`Spec.Timeout` defaults to 10 minutes and accepts durations up to 24 hours. Set `Commands.NoDefaultTimeout` to omit the default or `Spec.NoTimeout` to run without a deadline.

Snapshots include a byte offset and a configurable tail (1 MiB by default). Exit, nonzero status, explicit stop and timeout remain distinct. `tool.NewLocal` on Windows tries PowerShell 7, Windows PowerShell 5.1 and cmd.exe in order. `tool.LocalShellName()` reports the selection.

### SSH and SFTP

Use `tool.NewSSH` with `HostKeyCallback`. `Spec.Workdir` and `Spec.Env` require POSIX quoting. Relative directories start at the remote session directory. Variable names use ASCII shell identifiers. An invalid directory stops the script before execution.

For a host-managed SSH transport, set the same `DialContext` function on `tool.SSHConfig` and `sftp.Config`. The function receives the setup context, `"tcp"`, and the configured target address. The client owns the returned connection and closes it on failure, cancellation during setup, or normal close. `Close` must unblock transport reads and writes. Target authentication and `HostKeyCallback` still run against the configured target. For SFTP, `errors.Is(err, sftp.ErrSSHHandshake)` identifies an SSH handshake or authentication error.

## Runtime modes

Use `tool.PlanExploration` for planning with a stable catalog. `tool.PlanOnly` and `tool.PlanTools` support stricter read-only roles. Supply checklists via `PlanStore`. For in-memory goals call `Start`, `NextTurn` and `Charge`. A persistent host passes its restored snapshot and save callback to `tool.NewGoal` and handles errors from `Advance` and `RecordUsage` before publishing changes.

Set `prompt.Config.RuntimeMode` to `core.Swarm` or `core.Persistent` to select a special reasoning level. Both load the `swarm` workflow for a main agent with permission to spawn agents. Persistent also loads the `persistent` workflow for continued execution and independent verification. Children and standalone reviewers use their own instructions.

`prompt.Prepare` and `prompt.PrepareProviders` select the highest supported effort for the main agent using the step model's optional `ReasoningLevels() []string` method. Without advertised levels the request uses the provider default. `core.HighestEffort` ranks standard levels from `none` through `max` regardless of order. Catalogs with custom IDs must list levels from lowest to highest.

Set `prompt.Config.Subagent` for delegated work. The parent chooses each child's effort through `TaskSpec.Reasoning`. If omitted, the task factory supplies the ordinary `TaskSetup.Effort` for the child's model and role. This also applies to automatic verification. Task events record the parent's workflow in `runtime_mode` and the child's selected level in `reasoning_effort`.

`tool.Runtime.Bind` installs a finish review on `core.AgentStreamCall`. Both modes collect local child results before delivery. Persistent then runs independent verification during execution. Hosts include `Runtime.Step` in prompt preparation, expose `Runtime.Sleep` during persistent execution and checkpoint `RuntimeState` with the turn.

Core buffers candidate text until review. A finish decision can accept the answer, supply private feedback for the next step, or replace the answer with a blocker. Each independent verifier starts with a fresh task context and reports `passed`, `needs_work`, `waiting` or `blocked` with evidence. The parent can continue without creating a new user turn. The 24-hour work window refreshes every 12 hours. A waiting Cloud turn releases its worker until a saved wake time or steering input. Code uses a cancellable in-process timer.

The verifier sees `codemode` and any granted `read`, `view` and `shell` tools directly, without `handoff`. Other granted operations, including `report_verification`, are available through scripts. Inspect the schema with `return await api("report_verification")`. A successful submission ends the verifier's turn.

```js
return await tools.report_verification({status: "needs_work", evidence: "The empty input case still fails."})
```

A waiting verdict requires a positive `delay_ms`. The SDK, Cloud and Code accept the verdict only from a completed script's final `tools.report_verification` receipt. A direct tool call or JSON in the final text cannot submit a verdict.

## Delegated task contracts

A `TaskManager` factory creates child sessions. Propagate the parent mode with `tool.WithPlanMode`, read it via `tool.InPlanMode` and set `prompt.Config.Subagent`. Declare tools added in `PrepareStep` with `TaskSetup.DynamicToolNames`. The parent's allowed tool list and dispatch authorization still apply. A nil `TaskSetup.MaxRetries` inherits the Core retry budget.

### Code Mode subagents

The example hosts, Cloud and Code register `tool.SubagentTools(scope, true)` in the main session. Children receive the smaller catalog from `tool.SubagentTools(child, false)` and run scripts with their own role and tool permissions. A new `codemode` call can run several checks together.

```js
const checks = await Promise.all(["src", "tests"].map(folder =>
  tools.clara__subagent__spawn({
    name: "check-" + folder, task: "Inspect " + folder, tools: ["read", "files"],
    once: true, schema: {
      type: "object", required: ["findings"],
      properties: {findings: {type: "array", items: {type: "string"}}}
    }
  })))
return checks
```

Without a wait, `spawn` returns the child's `name`, stable `conversation` ID and granted `tools`. Use `(await tools.clara__subagent__list({archived:true})).agents` to inspect current and archived children. The parent also receives a `tools` array of available names and descriptions. Unknown selectors are ignored. The host still applies the child's role and current access.

A child inherits its model or accepts a Clara alias or `{provider, model, thinking}`. Set `reasoning` on `spawn` to choose an effort supported by that model. An explicit level overrides `model.thinking`. Use `update` to change the model, reasoning, location or tool selection on the next model request, including while the child is running. For example, `tools.clara__subagent__update({name: "check-src", reasoning: "high"})` changes only the reasoning level. Pass `null` for an inherited setting. Use `tools: []` for an answer-only task. A nonempty selection enables Code Mode and child messaging. Grant `handoff` explicitly when selecting tools.

Use `wait: true` to await the first answer. `once: true` implies a wait and archives the child afterwards. When requests exceed the available worker slots, waiting spawns queue until a slot opens. An object schema adds the direct `reply` tool to that child for its first assignment. Invalid arguments return validation feedback. A valid reply ends the tool round and resolves the caller with `{result}`. A final text response without a required reply prompts one correction. Another omission, cancellation or execution failure returns `{error}`. Plain waits return `{text}` on success. An asynchronous assignment reports back to its sender. The host still records assignment revisions and evidence.

The host stores the parent call ID and child task ID in a task record at delivery, then saves the answer before settling the Promise. `tool.SubagentRecovery` reads the latest record in the active turn. A completed child returns its saved answer. An interrupted worker returns an error for an acknowledged assignment. An unknown delivery keeps the script suspended. Recovery never starts another worker or resends a message. The host checkpoints changed child transcripts, settings, answers and archive state with script receipts. Each changed child snapshot is gzip-compressed once. Readers accept both compressed snapshots and older plain JSON. Older binaries that only accept JSON cannot restore newly compressed snapshots. The host moves those changes into the conversation when the parent step finishes. Reopening a conversation restores these records even after context compaction. The next explicit `send` reopens the same child with its saved history and current host capabilities. An interrupted assignment remains stopped until the caller supplies new input.

### Task backend

| Field | Contract |
| --- | --- |
| `task_name` | Unique within the scope and matches `^[a-z0-9_]{1,100}$`. Invalid names fail without starting a task. |
| `role` and `message` | A supported role and a complete nonblank brief. The host defines roles and permissions. |
| `fork_history` | Defaults to false. A fork carries conversation history only. |
| Model and reasoning | Omit for host defaults. External ACP roles support neither overrides nor history forks. |

Hosts can also register task controls for specialized backends such as external ACP agents. Scripts discover these operations with `return await api("agents")`. `tool.SpawnAgent` returns immediately. `tool.RunTask` waits and keeps the child open. Use the returned ID for `send_message`, `followup_task` or `interrupt_agent`. A `wait_agent` timeout leaves the task running. The default wait is ten minutes and `timeout_ms` can shorten it. Use `list_agents` to find existing work. Check the result before `close_agent` releases the child and descendants.

In `ScopeOptions`, set `ResolveSource` to read a source from the active conversation and `History` to provide evidence for parent checks. `TaskSpec.Sources` and `TaskSpec.Acceptance` are optional. A task with criteria yields a pending report. Use `TaskReviewer.Review` to record ordered checks against its ID. `ObservedChecks` extracts paired reads and command outcomes. Missing results and running commands cannot substantiate a passing mechanical check.

Use `AgentResult.CompletionError()` when consuming results directly. An exhausted output budget can retain partial text. `Session.Wait` returns `ErrOutputTruncated` for this outcome, and ACP reports `max_tokens`. Inspect committed work before requesting a shorter continuation.

### Repeatable delegation comparison

Run `go test ./internal/coding -run '^TestDelegationReplay$' -count=1 -v`. Each `delegation_replay` JSON line compares one workspace scenario and strategy. Fixtures exercise a lookup, a cross-module reference, a checked artifact and separate writes in a shared directory. They run through the normal Code tools with direct execution, the same model alias or a second model alias. Delegated shared-directory workers must overlap.

The report counts model calls and repair requests. Side effects count actual appended artifact lines, so duplicate writes are visible. Latency is in microseconds from turn start to the first verified workspace result and to completion. These local fixtures provide no token counts or provider cache data. Those fields stay null. The measurements exercise orchestration and omit provider quality, cost and network latency. They do not select production defaults.

## ACP and MCP

Import ACP from `clara/pkg/core` and adapt tasks with `tool.NewACPTaskBackend`. Relay lives in `clara/pkg/model/relay`. Use [the ACP guide](acp.md) for editor integration.

For `clara/pkg/tool/mcp`, `mcp.ConnectWithProgress(ctx, configs, report)` synchronously reports the next server, previous attempts and total in `mcp.StartupProgress`. Read `Manager.Statuses()` for results and tool counts. Set `mcp.ServerConfig.ProtocolVersion` to request a supported version or leave it empty for SDK negotiation.

## Examples and checks

| Command | Purpose |
| --- | --- |
| `go run ./examples/basic` | Synchronous calls without a session |
| `go run ./examples/streaming` | Incremental model callbacks |
| `go run ./examples/custom-tool` | Custom tools and arguments |
| `go run ./examples/custom-model` | Model selection at each step |
| `go run ./examples/custom-fs` | An in-memory filesystem and a separately registered read tool |
| `go run ./examples/subagent` | Delegation and result delivery on the same runtime |
| `go run ./examples/relay` | HTTP, SSE, and WebSocket relay with `CLARA_CORE_UPSTREAM_URL` |
| `go run ./examples/acp` | ACP stdio, session recovery, and MCP injection |

Run `sh scripts/check-code.sh` for CLI and shared-package changes.

## Migrating a host to Code Mode

- Remove the `prompt.Config.CodeMode`, `TaskSetup.CodeMode` and `PrepareStepResult.DisableCodeMode` switches. Omit an empty `AgentStreamCall.CodeMode`. Keep a per-run value when supplying callbacks.
- Replace `core.ToolDefinitions` with `core.CodeModeDefinitions` for a main agent. Use `scope.PromptDefinitions(scope.PromptTools(items))` for a child.
- Register every client-side handler with `core.WithTools`. Migrate `NewExecutableProviderTool` handlers to `model.NewAgentTool` with an explicit input type. To require a script, select `codemode` in `ToolChoice` and name the desired operation in the prompt.
- Use `commands.Shell()` and [terminal tools](terminals.md) for command registration. Change scripts to `tools.shell(...)` and grant `shell` to delegated workers that need it. For Go process control use [Start and Poll](#background-commands).
- Submit independent reviews with `tools.report_verification`. Recover pending script questions from the saved session and committed receipts. Missing receipts cannot establish that a direct call completed.

## Migrating from Clara Core

Replace standalone `clara-code/pkg/...` imports with `clara/pkg/...`. For Clara Core, use these mappings.

| Old path | New path |
| --- | --- |
| `clara-core/agent` (package `agent`) | `clara/pkg/core` (package `core`) |
| `clara-core/agent/prompt` | `clara/pkg/core/prompt` |
| `clara-core/agent/errs` | `clara/pkg/util/errs` |
| `clara-core/agent/id` | `clara/pkg/util/id` |
| `clara-core/models/...` | `clara/pkg/model/...` |
| `clara-core/tools/...` | `clara/pkg/tool/...` |

## Evaluate background summaries

With `core.Session`, the standard prepare hooks share one background worker per session. The worker may finish after the foreground run returns. It can fill only the matching summary marker in the saved window. The next preparation validates the prefix before using it. Call `Session.Close` when done with the conversation. A reopened session can reuse the result or restart an interrupted summary from its saved boundary.

Custom hosts can use `prompt.SessionBackground` inside a prepare hook or own a `prompt.ConversationBackground` per branch. Serialize the save callback with other window writers and call `Close` when retiring the branch. A zero-value `BackgroundSummary` follows the caller's context. Set `Compactor.Scope` to identify the conversation, branch generation and source revision. Change the generation on rollback. Foreground preparation checks a finished summary at the next safe boundary and never waits for speculative work. A stale, failed or oversized candidate leaves the existing request intact until blocking compaction is necessary.

For explicit scheduling, capture history and window together with `Session.PromptSnapshotWithInputs`. Call `StartSummary` outside the session lock, offer the result once through `Compactor.Candidate` and cancel unused candidates. Use `SummaryCandidate.Result` to inspect background usage.

Run `go test ./pkg/core/prompt -run TestSummaryCandidate -bench BenchmarkSummaryCandidate -benchtime=30x` to compare foreground preparation and generated call counts. The fixture measures local processing and checks a known decision. It has no network latency, production billing or real cache data. Evaluate total calls, billed tokens, first-token latency, discarded candidates and decision accuracy with the actual provider when tuning the background threshold. An unreported cache count is unknown.
