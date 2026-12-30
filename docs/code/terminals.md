# Shared terminal windows

Use `shell` for a single command. Use the terminal tools from Code Mode for a persistent shell, interactive input or a job you want to keep running after the current turn. A window belongs to the conversation. People and agents can work in the same window.

## Single commands and execution steps

Direct and scripted `shell` calls stream combined standard output and error as plain UTF-8 text. The host groups small writes for up to 40 milliseconds to reduce display updates and flushes pending text at completion. Terminal escape sequences are removed across chunk boundaries. These updates leave shared terminal windows and their read positions unchanged.

While reasoning streams, the TUI shows one line above the composer. It follows the end of the latest nonblank line and animates the leading marker unless `tui.animations` is disabled. A public summary takes precedence when the same block arrives in both forms. The preview disappears when the stream ends or the assistant starts responding or using tools. Completed reasoning is visible only in the expanded view, including after session resume.

Code Mode uses the same status marker, bold name and indented output as Shell. To keep the transcript compact, each preview uses at most four rows. `Tools(…)` shows up to two rows of source followed by the call count and total elapsed time, including overlapping calls. The summary moves to the next row when space runs out. On very narrow terminals the preview prioritizes failures over counts and timing. The single result row shows the latest live Shell line during execution and prioritizes errors. Expanded calls use colored tool names and show `failed` and the exit code when available.

Press **Ctrl+O** in the composer to open a read-only snapshot on the main terminal screen. It includes the current conversation, saved reasoning, scripts and tool output, including steps folded in the main view. Each script shows the full source, calls in start order with status, elapsed time, arguments and saved results, then the script result.

The viewer opens at the end of the last page. Scroll within a page using the terminal's scrollbar, trackpad or mouse wheel. In tmux, use copy mode to scroll and leave it before sending keys to Clara. Press **←/→** or **Page Up/Page Down** to change pages and **Home/End** to jump to either end. The footer at the bottom of the page shows shortcuts and the current and total page counts.

Each page contains up to 1,000 wrapped content rows by default. Pages are counted back from the newest row, so the first page can be shorter. Resizing the terminal rewraps the snapshot. Set **Transcript page lines** in [`/config`](configuration.md#terminal-ui) to fit your terminal's scrollback capacity.

Pages that fit on screen redraw in place. Longer pages use native scrollback. Clara clears the terminal screen and scrollback to show one such page at a time and replays the compact conversation when you leave. This can remove terminal output from before Clara started.

The composer and cursor stay hidden. Running commands and replies continue in the background. Press **Esc** or **Ctrl+O** to return to the live conversation with your draft and fold choices intact. Reopen the viewer for a new snapshot. To remap **Ctrl+O**, set `toggle_steps` under `composer` in `keybindings.json`. Use `/run steps` to fold or reopen an execution section or a single script independently.

For direct calls, the command or arguments, status and elapsed time share at most two terminal rows. The default result preview uses up to two more rows, keeping recent Shell output and the beginning of other results. Errors take priority. Both previews follow the terminal width to keep long calls compact. **Ctrl+O** shows the full saved arguments and output.

A positive `tui.tool_output_lines` sets a custom number of wrapped output rows and puts the omission marker on a separate line. Zero hides direct output previews and the script result preview, keeping errors visible. The live Shell event carries up to 16 KiB of the UTF-8 tail to keep updates small. The preview shows the number of omitted screen lines when known and space permits. Otherwise it shows an ellipsis.

The live conversation uses the main screen for terminal scrolling, selection and copying. When a change reaches above the visible area, Clara clears the screen and native scrollback and replays the conversation at the current width. This returns to the bottom and can discard shell output from before Clara started. The terminal's scrollback capacity still applies. At a saved turn boundary, more than 32 MiB of cached display text triggers eviction of completed turns. Replay reads those turns from storage one at a time and keeps the active turn in memory. Terminal writes flush in batches at 64 KiB to avoid buffering the entire replay.

Expansion retrieves saved text from the original call, including text paged before model delivery. A tool's own range, such as a file read with a line limit, still applies. Missing or interrupted output can leave only a partial preview. Use `/run output` to inspect a single running or saved command or a saved script result. The viewer follows a running command until you scroll up. Press End to follow it again. Press **y** to request a clipboard copy using OSC 52 on supported terminals.

Clara Code appends incoming text to a running log under `CLARA_CODE_HOME/outputs`. The final activity references immutable output there, including short commands and nonzero exits. Cancelling a command or losing the runner can leave incomplete output. A live delivery failure does not change the exit status. Opening saved output never reruns a command.

ACP clients can advertise `dev.claracode/extensions` version 1 and `dev.claracode/executionSteps` set to `true`. Tool call metadata under `dev.claracode/` includes `runId`, `parentToolCallId`, `scriptId`, `toolGroup` and `expandSteps`. Each in-progress update carries a text delta and UTF-8 byte positions `offset` and `nextOffset`. Final command metadata includes `exitCode`, `outputBytes`, `incomplete`, `streamError` and `saveError`. For a command or a completed script, call `_dev.claracode/session/tool_output` with `sessionId`, `runId`, `callId` and a byte `offset` starting at zero. Read `text` and advance to `nextOffset` until it reaches `bytes`. More data may arrive while `running` is true. Each page uses the configured tool output byte budget, with room for at least one complete UTF-8 character.

ACP reads running logs by byte range. For saved output it verifies the full file on first access and caches only the most recent file’s SHA-256 block digests. Subsequent pages read and verify the overlapping 32 KiB blocks. This block size bounds extra reads while keeping the digest cache near 0.1% of the output size. Switching files or detecting a file change triggers full verification again. Paging always exposes the complete saved output.

## Persistent windows

| Script tool | Arguments | Result |
| --- | --- | --- |
| `clara__terminal__open` | Optional `name`, `cwd`, `command` | Starts a shell and optionally submits one command. |
| `clara__terminal__send` | `window`, `keys` | Sends text and named keys in order, such as `["pwd", "Enter"]` or `["C-c"]`. |
| `clara__terminal__read` | `window`, optional `offset` | Returns new output, or the range starting at an explicit byte position. |
| `clara__terminal__capture` | `window`, optional `scrollback` line count | Returns the current screen. |
| `clara__terminal__list` | None | Returns the conversation's windows and their status. |
| `clara__terminal__close` | `window` | Removes the window and requests shutdown of its shell and foreground job. On Cloud, `pendingClose: true` means shutdown is still unconfirmed. |

A window can be addressed by name, number or terminal ID. For open, send and read, set `wait` to `none`, `quiet` or `exit`, or use a multiline JavaScript regular expression in `match` and optionally set `ignoreCase`. Quiet means 500 milliseconds without new output. Open and send wait for quiet by default. Read returns immediately by default. The optional `timeout` is in seconds. The default wait budget is 5 seconds for send and 10 seconds for open and read. A wait timeout leaves the shell running. The optional `waited` field reports `match`, `quiet`, `exit`, `timeout`, `closed` when another participant removes the window, or `interrupted` for an interrupted window.

Use a full path or a path relative to the workspace for `cwd`. The shell does not expand `~` in this argument. A native terminal waits for the initial prompt to settle for 150 milliseconds before sending an opening command. It proceeds after 5 seconds even for a promptless shell. This startup period is separate from the requested wait. A standalone `Escape` before subsequent keys pauses for 100 milliseconds so applications can distinguish it from an Alt chord.

List returns `windows` ordered by number. Each window's `location` holds its initial `folder` and `machine` (`local`, `ssh://<alias>`, or `device://<id>`). The `opener` is `agent` or `person`. A running shell may have a `foreground` job. Where the host cannot determine this, it reports `foregroundUnknown`. A shell that has ended may have an `exitCode`.

All agents in a conversation share the incremental read position. Each pending read keeps the position it started from, including across a reconnect. A person's view, capture and explicit offset reads leave this position unchanged. Script reads preview the last 16,384 Unicode characters, matching Pi Roam's display size. A positive `skipped` counts omitted characters. Pass the returned `offset` to read the entire original range. Both `offset` and `nextOffset` count bytes of the underlying terminal stream, including escape sequences. Interactive full-screen programs return the visible screen while the alternate screen is active.

## Clients and recovery

Clients use JSON operations `open`, `send`, `read`, `list`, `capture`, `resize`, `release`, `rename`, `restart` and `close`. A client can send raw `text` and use `nextOffset` to continue reading terminal output with escape sequences. Supply a stable `requestId` when retrying the same action. Input receipts let a reconnecting script recover its result or continue waiting without typing a second time. An unconfirmed input is reported as uncertain. Read-only viewers can read, list and capture. The last person to type controls the window dimensions. Replies identify the viewer’s `control` state as `driving`, `following` or `available`. A viewer can pass `follow: true` to `resize` to follow the current dimensions if another viewer has taken control. Leaving a view sends `release` to let another viewer resize the window.

For an unnamed window, display the localized label `Terminal N` using the numeric `window` field. Keep `name` empty so a language change updates the label. To rename a window, send `{"op":"rename","window":1,"name":"build"}`. An empty or blank name restores the default. The operation saves the name without restarting the shell, consuming output or changing the active viewer.

Use **Interrupt command** to send Ctrl+C without closing the shell. The Web panel sends `ifIdle: true` with `close`. The server checks the current foreground job before terminating a shell. If a job is running or its status is unknown, the reply includes `busy: true` and the panel asks for confirmation. Confirming sends an unconditional close.

If the computer or SSH host is unreachable or the close reply is lost, Cloud removes the confirmed window from the conversation and returns its `window` and `terminal` with `pendingClose: true`. The program may still be running. Cloud retains a [pending close](../cloud/usage.md#manage-terminal-windows) across restarts and retries the shutdown on the original host. This never repeats terminal input. Hiding the panel or dismissing the confirmation leaves the window available for reconnection.

Cloud identifies the original computer by its account and installation ID. An SSH window uses the original host fingerprint and login. Changing the destination of an alias cannot redirect a pending close. Older SSH records without a verified target remain pending. Removing a pending record stops future retries. A request already sent may still take effect.

New windows start at 120 columns by 40 rows unless the client specifies both dimensions. The cross-platform PTY protocol uses positive signed 16-bit dimensions (up to 32,767 columns and rows, matching Windows ConPTY).

- Clara Code and the [device connector](../device-agent/README.md) start a detached PTY host on the executing machine. The host stores its endpoint, output and final status under the operating system user cache directory in `clara/terminals/<terminal-id>`. The connector can reconnect to the same host after it restarts.
- SSH terminals require POSIX and Python 3 on the remote host. Clara launches the remote PTY owner through SSH and reconnects through the same SSH account. Its files live in `~/.cache/clara/terminals/<terminal-id>` on that machine.
- A cancelled wait leaves the window running. An unreachable machine or an interrupted response from a running host is marked as reconnecting. A lost shell is reported as exited with unknown exit code when no exit record exists. Restart creates a new shell. It never reruns prior commands.
- Cloud opens windows only on connected devices and SSH hosts. A Cloud-local workspace supports file operations. Previous local terminal output remains available without recreating or replaying commands.
