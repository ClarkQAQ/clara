# Use a computer from Clara Cloud

Run [Clara Code](../code/installation.md) on the computer that owns the files. Choose the connection you need.

| Goal | How to start | Where tools run |
| --- | --- | --- |
| Use your Cloud models from Code | `clara-code login https://clara.example.com` | Code runs tools on this computer. |
| Give Cloud agents access to this computer | Run `clara-code device` or double-click `clara-code.exe` in Windows File Explorer. | Cloud agents can access files and run commands on this computer while the connector runs. |

## Connect and check access

Choose how to start the connector on the target computer.

- **Windows File Explorer.** Double-click `clara-code.exe`. The connector runs in the system tray without an open terminal. Running `clara-code` without arguments in a terminal still opens the terminal UI.
- **Terminal on Windows, macOS or Linux.** Run `clara-code device` and leave the terminal open. The command also shows an icon in the system tray or macOS menu bar when available. Over SSH, on a headless machine or without a working tray, use the terminal for status and sign-in.

1. The connector reuses your Cloud login. If prompted, edit the Cloud address and choose **Device code** or **Browser** in the terminal. A Windows launch from File Explorer shows the same choices on a local sign-in page. The tray can reopen that page, including a pending code, or start a new attempt after failure.
2. In Cloud, open **Settings → Devices → Local devices**. The new device appears enabled. Give it a name you can use in a conversation.
3. Ask a Cloud agent to list a directory on that device. For example, *“On my laptop, find the README in my Clara checkout and summarize the installation instructions.”* The connector uses your OS account. You can also ask it to copy a file to your Cloud library if your account has storage access.
4. To disconnect, quit from the tray, press Ctrl+C in the connector terminal or close that terminal. Cloud models remain available to Code.

Over SSH or on a headless Linux machine, **Device code** is preselected. Open the verification link on another device, check the short code and approve. Both devices need access to Cloud. No SSH port forwarding is needed. To select a method explicitly, use `clara-code device --method device-code` or `clara-code device --method browser`. Browser authorization requires access to the connector's loopback callback. For unattended startup, [sign in first](../code/usage.md#using-clara-cloud) with the same Code data directory.

Upgrade Cloud and Code together for device codes. For reverse proxies, check the [WebSocket route](../cloud/api.md#desktop-connections).

## Inspect device status

In **Settings → Devices**, hover over a local device or an [SSH host](../cloud/usage.md#connect-a-computer) to inspect the latest saved check. Cloud runs read-only system queries through the open connector or the host's SSH login, including configured jump hosts. No additional monitoring service is installed. SSH checks can record the first host fingerprint automatically.

Cloud discovers enabled devices at startup and when connections, account access, sessions or configuration change. A failed discovery retries after 60 seconds or on the next change, whichever comes first. Computers must have a live connector. SSH must be enabled globally. Each device waits 60 seconds after a check finishes, including failures, so slow checks do not overlap. Only the latest result and last complete hardware specification are retained. Open cards refresh on device activity and terminal changes through the [page event stream](../cloud/api.md#page-events).

| Reading | Source |
| --- | --- |
| CPU | Whole-machine utilization over a one-second sample on Linux and macOS, or the Windows system performance counter. CPU count includes logical processors. |
| Memory | Total minus available memory. Linux reports `MemAvailable`, Windows reports `AvailableBytes` and macOS estimates availability from free, inactive and speculative pages. |
| Disk | Used space as a share of capacity on the volume containing the login user's home directory. |
| Load | One-minute load average on Linux and macOS. A value of 2 represents a load of two tasks. |

Cloud uses the [HTTP request timeout](../cloud/limits.md#defaults-and-scope) and the configured command output size for each sample. Closing a preview stops that browser's reads. Background checks continue. A desktop's online state follows its live connection even if a system query fails. SSH status distinguishes a failed network dial from an unconfirmed login. Shell restrictions can leave an online host without resource readings.

Paused or disconnected devices retain the last complete hardware specification and its timestamp. A failed check hides previous usage. After two minutes without a completed check, Cloud also hides stale readings and reports an unknown SSH state. A new connector login or a change to the SSH target or route starts with no saved specification.

## Sign-in and device access

The CLI, terminal UI, ACP and connector share one login per [Code data directory](../code/configuration.md#configuration-files-and-precedence). `cloud.json` holds the instance address, installation ID, account ID and credential. The connector and sign-in locks live under `cloud/`.

Both launch methods use the same device ID. Only one connector can run per data directory, even while the tray is signed out. A second double-click leaves the existing connector running. A second `clara-code device` reports `device already running`.

| Action | Result |
| --- | --- |
| Disable the device in Cloud | Cancels operations and pauses access across restarts. The connector stays online and model access continues. |
| Enable the device | Restores access when the connector is online. |
| Lose the network | Ends pending requests. The connector reconnects without repeating those operations. |
| Sign out from the tray | Ends device and Cloud model access for all Code clients sharing the login. The tray stays open. Choose **Sign in** there to reconnect. |
| Run `clara-code logout` | Ends both kinds of access and stops the active connector. |
| Sign in to another Cloud instance | Once approved, replaces the login and stops the old connection. Start the connector again. |
| Revoke a login under **Active sessions** | Ends both kinds of access, including logins without a device. Offline clients learn of revocation on the next connection or request. |

Signing out clears the local credential, keeps the instance address and installation ID, and requests remote revocation. If Cloud is unreachable, revoke the session in the browser. Migrating from the former standalone Device Agent creates a separate installation identity. See [client compatibility](../cloud/upgrades.md#client-compatibility).

## Tool behavior

Cloud identifies devices by name, platform, shell, home directory and stable ID. Discover connected computers with `tools.clara__source__list({type: "device"})`. Supply `cwd: "device://ID/path"` to `shell` for one command. Open a [shared terminal](../code/terminals.md) for interactive commands. There is no folder registration step.

| Path | Example use |
| --- | --- |
| `device://ID/absolute/path` | Address a file or directory on a Unix host. |
| `device://ID/C:/Users/name` | Address a Windows user directory. |
| `local:///mnt` | Return to the Cloud workspace. |

Replace `ID` with the device ID. Supply a full URI for each file operation. Use `clara__transfer__copy` or `clara__transfer__move` to transfer files and directories between hosts. Cloud local paths support file tools only.

For both tools, specify the full destination with `to`. An existing destination causes a conflict by default. Use `overwrite: true` to replace a file or an entire directory, including entries found only in the previous destination. A cross-host move publishes the destination before changing the source.

### Recover a moved file

A successful `clara__transfer__move` leaves no recovery files. After publishing the destination, Clara temporarily renames the source to a sibling named `.clara-moved-<id>`. It verifies the copied entries, removes children before parents and removes only empty directories. A file handle stays open across deletion so Clara can detect and recover writes that arrived between the final check and deletion.

If another writer changes an entry, Clara stops cleanup. It restores the original name when possible without replacing a newer file. Otherwise the error identifies the recovery location. For a partially cleaned tree, the destination contains the published copy and the recovery tree contains the remaining entries. If a connection fails during deletion, the outcome may be unknown. Check the reported paths before retrying. Writes through an old handle after cleanup completes cannot be recovered.

An updated connector advertises `file_transfers` for directory batches, canonical paths, single-directory creation and exclusive renames. A device used as a cross-host move source also needs `verified_removal` for `remove.verified`. Cloud checks this capability before changing the destination. Cloud sends file data in frames of up to 1 MiB. The connector streams multi-frame uploads to a temporary file and publishes it after the final frame. It sends directory listings in batches of up to 256 entries to keep messages small. Neither batch size limits the total transfer. Older connectors keep ordinary file access. Update Clara Code and restart the connector if the operation requires exclusive creation or renaming.

The foreground connector uses the local Code HTTP request timeout for sign-in network calls, the WebSocket upgrade and the initial greeting. Cloud uses its current HTTP request timeout for the greeting, control messages and idle heartbeat checks. While calls are active, Cloud continues to check credentials and skips idle probes. A revoked device disconnects immediately. SSH and SFTP setup for standalone operations follows the same Cloud setting. A tool owns its execution deadline through connection setup and file I/O. Standalone file transfers use the HTTP interval for stalled data. A heartbeat cannot extend a file transfer.

New connectors advertise `command_chunks` in the greeting. Commands and environment variables that exceed 1 MiB travel in ordered `exec.chunks` frames with one request ID. The connector starts a command only after decoding its final frame. A pause or cancellation discards pending pieces. Older connectors can still receive an ordinary `exec` message if it fits their two-MiB frame limit. Larger requests return `unsupported` before dispatch. The operating system may still reject a command that exceeds its argument or environment limits.

Commands require chunked output support in both Clara Cloud and Clara Code. An incompatible pair returns `unsupported` before starting the command. Update the product named in the error and restart the connector. File access, the device ID and the shared login remain available.

## Recover a disconnected task

A persistent Cloud conversation can wait for an enabled device when the tool batch sent no device request. Cloud releases the worker slot and keeps the task, working directory and original login in its checkpoint. The same login must reconnect and the device and conversation must be active. A new instruction can interrupt the wait. Stopping the task or replacing the login ends the wait. Temporary chats and other modes receive the tool result directly.

Cloud checks the final reply and any received output before deciding how to continue. Request IDs are local to a connection. The connector never replays a command or file change after reconnecting. A heartbeat records an outstanding device change before sending a command or write. If Cloud restarts before all final acknowledgements are saved, check the device and confirm the interruption before another heartbeat can run.

| Tool result | How to proceed |
| --- | --- |
| `device_not_dispatched` | The request did not reach the transport. Continue the unsent work on the original device. |
| `device_outcome_unknown` | A command or write may have run. Check partial output and the device, then acknowledge the interruption. Confirmation alone does not replay the operation. |
| `device_read_incomplete` | A read was interrupted. Check the missing data before using the result. |
| `device_output_incomplete` | The command returned a final response with incomplete output. Inspect the original result without repeating the command. |
| `device_paused` | Re-enable the device to use it. |
| `device_session_changed` | The waiting task ended because its original login was revoked or replaced. |
