# Prompt and Context Architecture

The shared runtime keeps the durable transcript, the context journal and the
model-visible projection separate. Code, Cloud and SDK hosts use the same
window to assemble requests. The provider receives the complete input on each
call. New ordinary context extends the previous input prefix.

## Request composition

The first developer message contains the base, role, capability instructions
and applicable workflows. The current mode notice activates the listed
workflows. A window loads the full text of each workflow on first use and after
a revision. Switching back to an unchanged workflow only needs a mode notice.

Contextual user messages contain scoped AGENTS instructions, skill catalogs
and knowledge sources, environment fields, then task state and memory. Real
submissions always remain separate. A change uses the original role, kind,
source and scope to identify its predecessor. Only new changes at the same
boundary are grouped. Rendering never moves a previously emitted entry or
inserts text between a tool call and outstanding results.

| Refresh event | Context |
| --- | --- |
| Window creation | Stable collaboration rules and role |
| Capability change | Applicable tool guidance and schemas |
| Input delivery | Mode, instructions, skills, date, time zone and memory |
| Completed tool batch | Working directory, access, checklist, goal, tasks and terminals |
| Request projection | Currently authorized identity, shared sources and media |

Cloud resolves live fragments against their saved digests. An unchanged source
keeps its position. Revoked or replaced material is removed from the old
position, which can invalidate part of the prefix. Live bodies are excluded
from the window checkpoint. Cloud timestamps retain the time zone of delivery.
Media is associated with the originating input or completed tool batch.

The initial environment contains `cwd`, a shell name such as `bash`, `current_date`,
`timezone`, and `filesystem` with workspace roots and the actual access boundary.
Code uses native paths under current-user OS permissions. Agent and Plan
share a tool catalog. Plan supports exploration with commands and SSH. The
host authorizes individual actions and keeps standalone Review read-only. Model identity, image support and token windows remain in model routing,
capability enforcement and budget management, not environment prose. Precise
`timestamp` and `local_datetime` fields are not injected. Date guidance in the
public base template explicitly forbids inferring a precise clock or sending time
from a date. Other hosts can supply this same structure through
`prompt.Environment.Fragments()` without importing Clara application packages.

The client still sends the complete request history with `store=false`; stable
placement allows a provider to reuse its prefix cache. It does not guarantee a
particular hit rate or eliminate required rules from the request.

Fragments are request-only. Their metadata describes provenance and validity,
not extra instruction authority. AGENTS rules remain contextual user instructions;
file contents, attachments and tool results do not become developer policy.
The host enforces Plan/Review permissions independently of model compliance.

Responses sends the first `developer` message in `input`, where the base and
initial policy can be reused by prefix caching. Completions uses the same order
in `messages`. The provider exposes `ProviderOptions.Instructions` and the
opt-in `provider.WithSystemInstructions(true)` mapping for callers that use the
Responses `instructions` field. Unknown roles and non-text developer content
fail before dispatch. Local metadata stays off wire.

Templates receive structured path and command parameters; their text is not
repaired with substring replacements. `prompt.System`, `prompt.Default` and
`prompt.Context.Message` remain available for existing hosts. New hosts can use
`Policy`, `Fragment`, `LoadWindow` and `Window.PrepareWithBase`, or the layered
`Prepare` helper. `Assemble` remains a stateless compatibility helper.

## Context checkpoints

`core.State.ContextState` is optional host-owned JSON, separate from `Messages`.
`PrepareStepFunctionOptions.ContextState` supplies it to the host, and a non-nil
`PrepareStepResult.ContextState` checkpoints its replacement before model dispatch.
JSON null resets it. `AgentStreamCall.OnContextState` observes the checkpoint;
`Session.ContextState()` returns a copy. Failed persistence prevents dispatch and
retains the prior window. JSON is bounded by `core.MaxContextStateBytes` (8 MiB).

Window v2 stores ordered changes and reconstructs the active snapshot from
them. Version 1 checkpoints upgrade at the next preparation. Invalid anchors
and unsupported versions fail validation. The journal is bounded to 8192
entries and the Core JSON limit. Hosts check window pressure before dispatch.

A queued input carries its captured context through interruption and recovery.
The session assigns each snapshot a transcript boundary when it consumes the
input. The journal and pending input state are committed together before
dispatch. A verified branch or rewind uses `Window.Cut` to recover only the
prefix in scope. A different transcript gets a fresh window. Compression and
folding use `Window.Remap` to transfer effective state and the boundaries of
pending inputs. When restoring older
Clara windows, the host removes obsolete environment
fields (`project_root`, `model`, `image_input`, `effective_context_window`,
`local_datetime`, `timestamp`) from a copied snapshot and journal. Empty entries
are dropped; mixed entries retain their other changes and original anchors. No
withdrawal messages are emitted for removed fields. The cleaned window is saved
with the normal atomic checkpoint, without rewriting raw conversations or replay.
Old sessions without the optional field rebuild a prefix. Live terminal,
goal and task state is rechecked on recovery; historical process IDs grant no live
capability. None of this journal is included in terminal replay or editable prompts.

## Window budgets and compaction

Clara checks the established history before adding a new submission and before a
model continuation. The trigger is the lower of the effective window and
`auto_compact_context_percent` of the raw window. The default and maximum
percentage is 90. A model without a declared window uses a 256K-token heuristic.
A final answer ends the turn even when the threshold was reached.

An upstream token total covers the response that reported it. Clara adds the cost
of local messages delivered after that response, including tool results and steering.
The estimate counts model-visible UTF-8 text at about four bytes per token and a
standard image at about 1,844 tokens. Text-only models use their text projection.
If no usage sample matches the history, Clara estimates the established window.
The status line shows the latest model usage or, just after compaction, an estimate
for the replacement window. Cumulative usage and cache statistics record provider
measurements.

Clara sends the history to the same model with its original message roles, adds a
final user instruction asking for a handoff, and omits tools. It inherits the model's
configured output limit. An unset limit lets the provider choose its default.
A provider-reported input overflow drops the oldest eligible history item from a
temporary copy and retries. Tool calls and results are removed together. A cancelled
request, a truncated answer or an empty summary leaves the original history intact.

A successful replacement ends the summarized history with a user-level handoff.
Up to 20,000 estimated tokens of recent user text are retained in chronological
order, subject to the host's window budget. Attachments belonging to the active
submission or its steering remain available. New submissions awaiting dispatch
follow the handoff. Earlier handoffs inform the next summary. Pending tool calls
delay automatic compaction until their results arrive.

The window and replacement history are checkpointed together. Restored sessions
can read older handoffs and rebuild missing estimates. Original terminal replay,
attachments and fork points remain available after compaction.

## Prefix diagnostics

`Window.Observe` compares hashes of the model-visible messages and normalized
tool declarations against the previous prepared request. The report records
the matching message count, estimated prefix and additional message tokens,
the first difference category and the changed fragments. The transcript
fingerprint checks journal ownership. The usage signature controls whether
to reuse a token estimate. These are separate checks. Only provider usage
reports actual cached tokens.

## Verification

Tests use deterministic models and local Responses/Completions endpoints. They
cover role conversion, request ordering, rule replacement and removal, lazy skill
loading, child/Plan/Review/ACP dates and permissions, real tool schema errors and corrected calls,
media projections, compaction rollback, parallel tool pairs, and old-session forks.
The existing PTY/tmux suite verifies that these changes preserve inline rendering.
`sh scripts/check-code.sh` also runs race tests, vet, lint, and builds.


## Explicit skill mentions and availability

The composer inserts `$skill-name` as a user mention, preserving surrounding text
and attachments. The public skills template tells the model to load that catalog
entry with `read_skill` before following its workflow. Selection does not preload
all skill bodies or promote their instructions to developer policy.

Clara's management UI stores disabled canonical skill-file paths in its data
directory. Discovery resolves project precedence before filtering disabled entries;
it never falls back to a shadowed definition because the winning one is disabled.
The catalog refreshes on input. The declarations of `read_skill` and
`read_skill_resource` remain available with an empty catalog. Calls resolve
current availability. A catalog change produces a replacement or removal delta. Already-read conversation text remains historical content; toggles
are not a new filesystem permission boundary.
