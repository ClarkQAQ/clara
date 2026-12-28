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

1. The connector reuses your Cloud login. If a browser opens, enter your instance address when prompted and approve the request. For local testing, use `http://localhost:8080`. You can reopen the sign-in page or retry from the tray. In a terminal, you can also follow the printed link.
2. In Cloud, open **Settings → Connections → Local devices**. The new device appears enabled. Give it a name you can use in a conversation.
3. Ask a Cloud agent to list a directory on that device. For example, *“On my laptop, find the README in my Clara checkout and summarize the installation instructions.”* The connector uses your OS account. You can also ask it to copy a file to your Cloud library if your account has storage access.
4. To disconnect, quit from the tray, press Ctrl+C in the connector terminal or close that terminal. Cloud models remain available to Code.

For a headless machine the browser must reach its loopback callback. Over SSH, forward the port in the printed link to the same local port before opening it. For reverse proxies, check the [WebSocket route](../cloud/api.md#desktop-connections).

## Sign-in and device access

The CLI, terminal UI, ACP and connector share one login per [Code data directory](../code/configuration.md#configuration-files-and-precedence). The file `cloud/state.json` holds the instance address, installation ID, account ID and credential.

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

Cloud identifies devices by name, platform, shell, home directory and stable ID. Choose a device path with `tools.pwd({path})` to select the working directory for `bash` and relative file paths. Open a [shared terminal](../code/terminals.md) for interactive commands. There is no folder registration step.

| Path | Example use |
| --- | --- |
| `device://ID/absolute/path` | Address a file or directory on a Unix host. |
| `device://ID/C:/Users/name` | Address a Windows user directory. |
| `local:///mnt` | Return to the Cloud workspace. |

Replace `ID` with the device ID. Set the working directory with `pwd` to keep subsequent tools on the same host, or supply a URI for a single operation. Use `copy` to transfer files between hosts.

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
