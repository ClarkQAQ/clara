# Use a computer from Clara Cloud

Run [Clara Code](../code/installation.md) on the computer that owns the files. Choose the connection you need.

| Goal | Command | Where tools run |
| --- | --- | --- |
| Use your Cloud models from Code | `clara-code login https://clara.example.com` | Code runs tools on this computer. |
| Give Cloud agents access to this computer | `clara-code device` | A Cloud agent can direct files and commands to this computer while the connector runs. |

## Connect and check access

1. In a terminal on the target computer, run `clara-code device`. If you already signed in, it uses that login. Otherwise open the printed link, enter your instance address and approve the request. For local testing, you can use `http://localhost:8080`.
2. Leave that terminal open. In Cloud, open **Settings → Connections → Local devices**. The new device appears enabled. Give it a name you can use in a conversation.
3. Ask a Cloud agent to list a directory on that device. For example, *“On my laptop, find the README in my Clara checkout and summarize the installation instructions.”* The connector uses your OS account. You can also ask it to copy a file to your Cloud library if your account has storage access.
4. Press Ctrl+C in the connector terminal when finished. Cloud models remain available to Code.

For a headless machine the browser must reach its loopback callback. Over SSH, forward the port in the printed link to the same local port before opening it. For reverse proxies, check the [WebSocket route](../cloud/api.md#desktop-connections).

## Sign-in and device access

CLI, terminal UI, ACP and the connector share one login per [Code data directory](../code/configuration.md#configuration-files-and-precedence). The file `cloud/state.json` holds the instance address, installation ID, account ID and credential. Only `clara-code device` opens the reverse WebSocket. Run one connector per data directory.

| Action | Result |
| --- | --- |
| Disable the device in Cloud | Cancels operations and pauses access across restarts. The connector stays online and model access continues. |
| Enable the device | Restores access when the connector is online. |
| Lose the network | Ends pending requests. The connector reconnects without repeating those operations. |
| Sign in to another Cloud instance | Once approved, replaces the login and stops the old connection. Start `clara-code device` again. |
| Run `clara-code logout` | Clears credentials, ends both kinds of access and requests remote revocation. Retains the instance address and installation ID. |
| Revoke a login under **Active sessions** | Ends both kinds of access, including logins without a device. Offline clients learn of revocation on the next connection or request. |

If logout cannot reach Cloud, revoke the session in the browser. Migrating from the former tray program creates a separate installation identity. See [client compatibility](../cloud/upgrades.md#client-compatibility).

## Tool behavior

Cloud identifies devices by name, platform, shell, home directory and stable ID. Choose a device path with `tools.pwd({path})` to select the working directory for `bash` and relative file paths. Open a [shared terminal](../code/terminals.md) for interactive commands. There is no folder registration step.

| Path | Example use |
| --- | --- |
| `device://ID/absolute/path` | Address a file or directory on a Unix host. |
| `device://ID/C:/Users/name` | Address a Windows user directory. |
| `local:///mnt` | Return to the Cloud workspace. |

Replace `ID` with the device ID. Set the working directory with `pwd` to keep subsequent tools on the same host, or supply a URI for a single operation. Use `copy` to transfer files between hosts.

Commands require chunked output support in both Clara Cloud and Clara Code. An incompatible pair returns `unsupported` before starting the command. Update the product named in the error and restart `clara-code device`. File access, the device ID and the shared login remain available.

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
