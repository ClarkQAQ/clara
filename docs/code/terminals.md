# Shared terminal windows

Use `bash` for a single command. Use the terminal tools from Code Mode for a persistent shell, interactive input or a job you want to keep running after the current turn. A window belongs to the conversation. People and agents can work in the same window.

## Single commands and execution steps

Direct and scripted `bash` calls stream combined standard output and error as plain UTF-8 text. The host groups small writes for up to 40 milliseconds to reduce display updates and flushes pending text at completion. Terminal escape sequences are removed across chunk boundaries. These updates leave shared terminal windows and their read positions unchanged.

Execution sections and scripts start collapsed. Set `tui.expand_steps = true` to expand them while they run and collapse them on completion. Folded sections use the same alignment as other activity lines, with a trailing `▸`. For example, `↳ Code Mode · 2 scripts · 2s ▸` represents two scripts between messages. The summary includes failures and cancellations. It omits a separate step total when the activity count already conveys it.

Each top-level call counts once. A public reasoning summary counts once per assistant message. Calls inside a script appear under the script and only contribute to its call count.

Press Ctrl+O to toggle the last section. Use `/steps` to toggle another section or an individual script inside an expanded section. Manual choices survive new output and completion in the current view. Reopened history starts collapsed. Configure the shortcut through `tui.keymap.composer.toggle_steps`.

The command preview shows the last ten lines by default. Set `tui.tool_output_lines` to change the line count or use zero to hide the preview. Each activity keeps up to 16 KiB of the UTF-8 tail to bound live display updates. Use `/output` to inspect the full text of a running or saved command or a saved script result. The viewer follows a running command until you scroll up. Press End to follow it again. Press **y** to request a clipboard copy using OSC 52 on supported terminals.

Clara Code appends incoming text to a running log under `CLARA_CODE_HOME/outputs`. The final activity references immutable output there, including short commands and nonzero exits. Cancelling a command or losing the runner can leave incomplete output. A live delivery failure does not change the exit status. Opening saved output never reruns a command.

ACP clients can advertise `dev.claracode/extensions` version 1 and `dev.claracode/executionSteps` set to `true`. Tool call metadata under `dev.claracode/` includes `runId`, `parentToolCallId`, `scriptId`, `toolGroup` and `expandSteps`. Each in-progress update carries a text delta and UTF-8 byte positions `offset` and `nextOffset`. Final command metadata includes `exitCode`, `outputBytes`, `incomplete`, `streamError` and `saveError`. For a command or a completed script, call `_dev.claracode/session/tool_output` with `sessionId`, `runId`, `callId` and a byte `offset` starting at zero. Read `text` and advance to `nextOffset` until it reaches `bytes`. More data may arrive while `running` is true. Each page uses the configured tool output byte budget, with room for at least one complete UTF-8 character.

## Persistent windows

| Script tool | Arguments | Result |
| --- | --- | --- |
| `clara__terminal__open` | Optional `name`, `cwd`, `command` | Starts a shell and optionally submits one command. |
| `clara__terminal__send` | `window`, `keys` | Sends text and named keys in order, such as `["pwd", "Enter"]` or `["C-c"]`. |
| `clara__terminal__read` | `window`, optional `offset` | Returns new output, or the range starting at an explicit byte position. |
| `clara__terminal__capture` | `window`, optional `scrollback` line count | Returns the current screen. |
| `clara__terminal__list` | None | Returns the conversation's windows and their status. |
| `clara__terminal__close` | `window` | Terminates the shell and removes the window and its hosted log. |

A window can be addressed by name, number or terminal ID. For open, send and read, set `wait` to `none`, `quiet` or `exit`, or use a multiline JavaScript regular expression in `match` and optionally set `ignoreCase`. Quiet means 500 milliseconds without new output. Open and send wait for quiet by default. Read returns immediately by default. The optional `timeout` is in seconds. The default wait budget is 5 seconds for send and 10 seconds for open and read. A wait timeout leaves the shell running. The optional `waited` field reports `match`, `quiet`, `exit`, `timeout`, `closed` when another participant removes the window, or `interrupted` when the Cloud interpreter lost a running command during a restart.

Use a full path or a path relative to the workspace for `cwd`. The shell does not expand `~` in this argument. A native terminal waits for the initial prompt to settle for 150 milliseconds before sending an opening command. It proceeds after 5 seconds even for a promptless shell. This startup period is separate from the requested wait. A standalone `Escape` before subsequent keys pauses for 100 milliseconds so applications can distinguish it from an Alt chord.

List returns `windows` ordered by number. Each window's `location` holds its initial `folder` and `machine` (`local`, `ssh://<alias>`, or `device://<id>`). The `opener` is `agent` or `person`. A running shell may have a `foreground` job. Where the host cannot determine this, it reports `foregroundUnknown`. A shell that has ended may have an `exitCode`.

All agents in a conversation share the incremental read position. Each pending read keeps the position it started from, including across a reconnect. A person's view, capture and explicit offset reads leave this position unchanged. Script reads preview the last 16,384 Unicode characters, matching Pi Roam's display size. A positive `skipped` counts omitted characters. Pass the returned `offset` to read the entire original range. Both `offset` and `nextOffset` count bytes of the underlying terminal stream, including escape sequences. Interactive full-screen programs return the visible screen while the alternate screen is active.

## Clients and recovery

Clients use JSON operations `open`, `send`, `read`, `list`, `capture`, `resize`, `release`, `rename`, `restart` and `close`. A client can send raw `text` and use `nextOffset` to continue reading terminal output with escape sequences. Supply a stable `requestId` when retrying the same action. Input receipts let a reconnecting script recover its result or continue waiting without typing a second time. An unconfirmed input is reported as uncertain. Read-only viewers can read, list and capture. The last person to type controls the window dimensions. Replies identify the viewer’s `control` state as `driving`, `following` or `available`. A viewer can pass `follow: true` to `resize` to follow the current dimensions if another viewer has taken control. Leaving a view sends `release` to let another viewer resize the window.

For an unnamed window, display the localized label `Terminal N` using the numeric `window` field. Keep `name` empty so a language change updates the label. To rename a window, send `{"op":"rename","window":1,"name":"build"}`. An empty or blank name restores the default. The operation saves the name without restarting the shell, consuming output or changing the active viewer.

Use **Interrupt command** to send Ctrl+C without closing the shell. The Web panel sends `ifIdle: true` with `close`. The server checks the current foreground job before terminating a shell. If a job is running or its status is unknown, the reply includes `busy: true` and the panel asks for confirmation. Confirming sends an unconditional close.

New windows start at 120 columns by 40 rows unless the client specifies both dimensions. The cross-platform PTY protocol uses positive signed 16-bit dimensions (up to 32,767 columns and rows, matching Windows ConPTY).

- Clara Code and the [device connector](../device-agent/README.md) start a detached PTY host on the executing machine. The host stores its endpoint, output and final status under the operating system user cache directory in `clara/terminals/<terminal-id>`. The connector can reconnect to the same host after it restarts.
- SSH terminals require POSIX and Python 3 on the remote host. Clara launches the remote PTY owner through SSH and reconnects through the same SSH account. Its files live in `~/.cache/clara/terminals/<terminal-id>` on that machine.
- A cancelled wait leaves the window running. An unreachable machine or an interrupted response from a running host is marked as reconnecting. A lost shell is reported as exited with unknown exit code when no exit record exists. Restart creates a new shell. It never reruns prior commands.
- Cloud workspace windows run the same built-in go-bash commands and mount paths as the conversation. Each window keeps its own directory, variables and functions. A Cloud restart restores output, the last completed command’s directory, exported and local variables, arrays and function definitions. It also preserves partially typed input at an idle prompt. Function bodies are parsed without running them. An interrupted command remains marked until the next input and is never replayed.
