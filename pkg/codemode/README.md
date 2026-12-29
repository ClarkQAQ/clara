# Code Mode

A script is a JavaScript async function body executed by [moejs](https://github.com/MoeForge/moejs). Each invocation gets fresh globals, a snapshot of the session store and its own tool catalog. The host passes the source through `Options.Code` and invokes `Run`. The script has no browser, Node or timer APIs.

On the OpenAI Responses API, recognized GPT-5 and later model families use a grammar-constrained `custom` tool. Its input is the original JavaScript source. Chat Completions, OpenRouter and unrecognized model IDs use the ordinary `{"code":"..."}` function schema. Cloud resolves managed aliases against upstream candidates. During failover the relay translates the tool declaration, call history and results for the selected protocol. A converted JSON call produces its source delta once the entire argument object is available. Inside Clara, streamed argument fragments concatenate to the same JSON object as the final call for both protocols.

```js
// @options: {"max_output_tokens": 2000, "timeout_ms": 60000}
const paths = ["README.md", "go.mod"]
const contents = await Promise.all(paths.map(path => tools.read({path})))
store("paths", paths)
return contents.map((s, i) => [paths[i], s.split("\n")[0]])
```

- `return await api()` lists the current catalog. Pass names, namespaces, arrays or a query such as `{query: "list", namespace: "clara__session"}`. A small namespace can be shown in full even for a scoped query. Pass a tool name to see its full TypeScript declaration, including argument notes, schema constraints and any output type supplied by the host.
- Clara attaches usage guidance to the current grants. `return await api("subagents", "terminals")` shows the available operations and their instructions. For example, the spawn options appear only when spawn is granted. Use the listed identifiers when calling tools.
- `ALL_TOOLS` is a frozen list of callable declarations. Each entry exposes `name`, `description`, `group`, `namespace`, `direct` and copies of the available `inputSchema` and `outputSchema`. See [tool groups](../../docs/code/tool-groups.md) for the host mapping and an export example. `await describeTool(name)` returns the same declaration as its list entry. `await describeNamespace(name)` returns its name, tool identifiers and any description or instructions. Hosts can attach `NamespaceDescription`, `Instructions` and namespace `Aliases` to a member of a group. Unknown names return `undefined` from the two description helpers.
- `await searchTools(query, {namespace, limit})` ranks names, descriptions, reachable input fields and namespace text. An explicit positive integer limit selects the requested number of top matches. Omit it for every match. `api` shows signatures for the first two search hits and a one-line outline for each remaining match.
- To keep discovery readable, `api` tries full documentation for each namespace, then a summary, then an index naming every tool if the group exceeds 6,000 UTF-16 code units. Summaries outline output objects two levels deep and show up to 120 units per parameter note. Search hits summarize tool descriptions longer than 600 units. Namespace instructions beyond 400 units link to `describeNamespace`. These presentation thresholds follow the Pi Roam discovery format. Full declarations and instructions remain available through the description helpers.
- A namespace can be written with dots or double underscores, for example `tools.clara.context.list` or `tools.clara__context__list`. Direct file tools use bare names such as `tools.read`. The host receives the original tool name, compact JSON arguments and a stable child ID like `parent/c1`. Host errors reject the Promise. When the host also returns JSON data with the error, the caught Error exposes it as `structuredOutput`. `Promise.allSettled` retains other results when a call fails.
- MCP servers use the namespace `mcp__<server>`. Use `return await api()` to discover it, then `return await api("mcp__repo")` for a server named `repo`. The server part uses ASCII letters and digits separated by single underscores, with a 30-character base and a hash suffix on name collisions. A missing base becomes `server`. Tool identifiers use Pi's 64-character provider format. Long or colliding names get a hash suffix. Only the script identifier changes. Calls still use the original server and tool names.
- Use `return await api("read", "shell")` or `return await describeTool("read")` to check parameters and return types without executing a tool. Declarations include field bounds, alternatives and nullable values. Check the specific tool's notes for related fields. `read` returns text only. Use a line `offset` or a UTF-8 `byte_offset` to continue a file page. Use `await tools.read({ref, byte_offset})` to continue retained output by reference.
- A declared string stays a string even when it contains valid JSON. The host can page a JSON result for the transcript while supplying the original object to the script. A rejected argument check runs no handler. Earlier calls in the script may already have completed.
- A tool returning a structured failure value can resolve even when the activity is marked as failed. Check `exitCode` for Shell and `isError` for MCP. An MCP call returns the server result including `content` and any `structuredContent`, with the top-level `_meta` removed. A transport error without a result rejects the Promise.
- `text(value)` and ordinary return values produce text. `console.log`, `info`, `warn`, `error` and `debug` produce a console block. `image(value)` accepts an image block, a base64 data URL, an object with an `image_url` data URL or an array of these values. PNG, JPEG, GIF and WebP images are identified by content and deduplicated. `exit()` ends a successful script. Failure keeps partial output and completed effects.
- Use `image(await tools.view({path}))` to select a workspace image. Vision models can also call `view` directly. In Code and the SDK, `tools.view` returns an image block with a `note` describing the source and size. For MCP results, pass each selected image block from `content` to `image`.
- Returning an image block also displays it. Objects and arrays preserve surrounding text and replace each displayed block with `[image]`. `text` and console calls use placeholders for image blocks and do not display the pictures. Keep blocks intact. Extracting or stringifying Base64 turns it into ordinary text.
- Cloud image tools return opaque references. The host checks source access, revision, lifetime and request budget each time it sends a selected picture to a model. Calling the tool alone leaves the picture out of the model request.
- In Clara, `await tools.clara__question__ask({questions})` pauses the script. Each synchronous call receives its own array of `{questionItemId, question, answer}` when the user replies. Skipped items are omitted. Skipping the entire batch leaves the script stopped. `tools.clara__question__ask_async` returns a posting receipt and lets the script continue.
- The [terminal tools](../../docs/code/terminals.md) share interactive windows with the user and retain the incremental read position between scripts.
- `store(key, value)` saves JSON. `load(key)` reads an independent copy. Storing `undefined` deletes the key. Return values and changes appear in `Result`. Only a successful result includes the new `Store` snapshot and `Writes` delta. A nil delta entry means deletion.
- The optional first-line `timeout_ms` sets a positive script deadline in milliseconds, including tool waits. The earlier host deadline applies if present. The journal stores an absolute signed 64-bit millisecond timestamp and rejects an overflowing duration. An explicit non-negative `max_output_tokens` budgets the preview at four Unicode characters per estimated token. `Result.Text` always contains the complete text. Hosts persist that text and append retrieval instructions when showing a shorter `Preview`. With no directive there is no extra preview or time limit. Host processing settings still apply.

## Compare images

Call `view` once per file. Collect the results before calling `image` to keep the comparison order independent of completion time.

```js
const pictures = await Promise.all(["before.png", "after.png"].map(path => tools.view({path})))
text("Before")
image(pictures[0])
text("After")
image(pictures[1])
```

The model receives the output in `text()` and `image()` call order. Each picture keeps its position on replay. A repeated selection keeps its first position. Console output stays in a separate block at the end. Use `image(pictures)` or return `pictures` to show both images together.

For hosts calling `Run`, `Result.ImageOffsets[i]` gives the UTF-8 byte position of `Result.Images[i]` in `Result.Text`. Use `PreviewImageOffsets` when `Preview` is shorter. Images inside omitted text appear after the omission marker in selection order. Older checkpoints without positions keep their original text-first layout.

Each selected image remains a separate model input, subject to the host's image budget and lifetime rules. To handle missing files individually, use `Promise.allSettled` and select the fulfilled values.

## Ordered submission

A host can name a final submission tool with `Options.FinalTool`. The scheduler dispatches that call alone after earlier running calls finish. A rejected submission lets the script correct the arguments. A response with `ErrStop` ends the script before later queued calls run. The journal records the tool name for replay. Other calls retain their normal parallelism. Clara uses this for `clara__verification__report` inside the [independent verifier](../../docs/code/core.md#runtime-modes).

## Recovery

Pass a new or previously persisted `Journal`. The caller owns the persisted copy and grants `Run` exclusive use of the in-memory record. The synchronous `Save` callback writes the complete journal before returning. Commit the final outcome and store changes together. An already committed outcome returns immediately. The caller decides which interrupted requests to resume and excludes explicit user stops.

Persist and load the entire `Journal` with `encoding/json`. Its final checkpoint stores receipts once, omits a repeated preview and records only changes to the initial store. Decoding reconstructs the complete `Result` and accepts older full checkpoints. A stored `null` remains distinct from a deleted key.

All JavaScript, Promise settlements and journal updates run on one goroutine. Host calls run concurrently up to `Options.Parallel` when positive. Propagate the context to every operation. The runtime cancels and joins outstanding callbacks on exit. Only the host callbacks can perform external work.

| Status | Recovery |
| --- | --- |
| `queued` | Recorded intent. The request can be dispatched. |
| `running` | Dispatch was admitted. Reconcile by child ID through `Recover`. Return `ErrUncertain` if the outcome cannot be confirmed. |
| `parked` | A durable wait returned `ErrParked`. The VM is released once only parked calls remain. Supply an answer through `Recover` or use `Journal.Resolve` outside `Run` and save the journal. |
| `ok`, `error` | The receipt and its delivery position were saved before settling the Promise. Replay uses that receipt. A host returning `ErrStop` succeeds and ends the turn. |
| `cancelled` | The script ended before the call was consumed. |

Replay uses the original catalog, store, clock, random seed and receipt order. `Date.now()` advances at receipt delivery and `performance.now()` measures milliseconds since the journal started. Neither clock goes backwards. Each invocation must match its recorded ID, arguments, tool name and delivery position. A mismatch or a change to the execution contract returns `ErrDiverged` before dispatching new work. Version 2 journals use the updated discovery and result contract. An unfinished version 1 journal fails the compatibility check before any new call is dispatched. No VM memory or closures are persisted.
