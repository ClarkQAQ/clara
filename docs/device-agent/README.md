# Clara Device Agent

Device Agent runs in the system tray or menu bar. It connects to your Clara Cloud account over an outbound WebSocket. Cloud runs the conversation, model and Agent. The desktop provides file operations and a native shell under the signed-in OS user. Clara Code and SSH are independent of the connector.

## Build and run

From the repository root, use Go 1.27.4 to run the connector on a desktop or build the standalone packages.

```sh
CGO_ENABLED=0 go run ./cmd/device-agent
sh scripts/build-device-agent.sh
```

The script writes to `dist/device-agent/` or the output directory passed as its first argument. It leaves the Clara Code packages unchanged.

| Desktop | Launch | Configuration directory |
| --- | --- | --- |
| macOS, Apple silicon | Open `Clara Device Agent.app` | `~/Library/Application Support/clara-device-agent` |
| Windows, x64 | Open `device-agent-windows-amd64.exe` | `%AppData%\clara-device-agent` |
| Linux, x64 or ARM64 | Run `device-agent-linux-amd64` or `device-agent-linux-arm64` in a desktop session with a StatusNotifierItem tray | `$XDG_CONFIG_HOME/clara-device-agent` or `~/.config/clara-device-agent` |

Build on macOS to include the application icon and an ad hoc signature. Distribution signing and notarization are separate steps. On each platform, the process stays in the tray until you quit. It does not install a startup service.

## Connect a computer

1. Open the tray menu and choose **Authorize**. Enter the Cloud origin in the browser, for example `https://clara.example.com`. For local testing, HTTP on loopback is supported.
2. Sign in to Cloud and approve the device. Device Agent saves the instance, installation ID, account ID and device credential in its own `state.json`. The temporary loopback server closes after sign-in.
3. Open **Settings → Connections → Local devices** in Cloud. A new device is enabled on first connection. Ask an ordinary conversation Agent or the personal Agent to use the computer by name. For example, ask it to find a report on your laptop and copy it to your Cloud library.

Device Agent reconnects after network interruptions. Only one instance uses the same configuration directory at a time. Existing Clara Code credentials and local transcripts are left untouched.

| Action | Effect |
| --- | --- |
| Disable in Cloud | Cancel device operations and pause Agent access. The connection stays online. The setting persists across restarts. |
| Enable in Cloud | Restore access when the device is online. |
| Quit from the tray | Disconnect and keep the saved session for the next launch. |
| Sign out from the tray | Disconnect, clear the local credential and request revocation on Cloud. The instance address and installation ID are retained. If Cloud was unreachable, revoke the remaining offline session in Cloud. |
| Revoke in Cloud | End the device session and remove it from the list. An offline connector learns about revocation when it reconnects. |

## Tool behavior

Cloud lists each available device by name, platform, shell, home directory and stable ID. File tools and `exec_command` accept `device://ID/absolute/path` or `device://ID/C:/Users/name` on Windows. The device home is a useful starting directory. Paths follow the current OS user's filesystem permissions. There is no folder registration step.

Use `pwd` with a device URI to switch the working directory for later tools. An explicit `local:///mnt/space` switches back to Cloud. Use `copy` to transfer files between workspaces. When a device goes offline, pending requests end and Cloud does not replay them on reconnect.

See the [Cloud protocol and proxy notes](../cloud/api.md#desktop-connections) for deployment details.
