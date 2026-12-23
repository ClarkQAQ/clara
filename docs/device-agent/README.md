# Connect a computer to Clara Cloud

[Install Clara Code](../code/installation.md) on the computer you want to use. In a terminal, run the foreground connector.

```sh
clara-code device
```

If you are signed out, open the sign-in link, enter your Cloud address and approve the request in the browser. You can also sign in ahead of time with `clara-code login https://clara.example.com`. HTTP is supported on loopback for local testing. On a headless computer, open the printed link in a browser that can reach the computer's loopback address. For SSH, forward the port in the printed link to the same local port before opening it.

While the command is running, Cloud Agents can work with files and run commands as your OS user. Open **Settings → Connections → Local devices** in Cloud to rename the computer or manage access. Ask a conversation Agent or the personal Agent to find a file on that computer and copy it to your Cloud library.

## Sign-in and device access

The CLI, terminal UI, ACP and foreground device process share a single login per [Clara Code data directory](../code/configuration.md#configuration-files-and-precedence). The current Cloud address, installation ID, account ID and credential are stored in `cloud/state.json`, separate from `config.toml`. Only `clara-code device` starts the reverse WebSocket. You can use Cloud models from another terminal even while the device is offline.

Only one foreground connector can run per data directory. It reconnects after a network interruption. The first connection registers an enabled device in Cloud.

| Action | Effect |
| --- | --- |
| Disable the device in Cloud | Cancel device operations and pause access. The connection stays online, model access continues and the pause persists across restarts. |
| Enable the device in Cloud | Resume device access when the computer is online. |
| Press Ctrl+C | Disconnect the device and keep the login. |
| Run `clara-code login` with another Cloud address | After approval, replace the login and stop the previous device connection. Run `clara-code device` to connect to the new instance. |
| Run `clara-code logout` | Clear the local credential, stop device and Cloud model access and request revocation. If Cloud was unreachable, revoke the remaining session in Cloud. The instance address and installation ID are retained. |
| Revoke a login in Cloud | End device and model access for that login. Use **Active sessions** even if the device has never connected. Offline clients learn of revocation on the next connection or request. |

The former Device Agent pairing is left untouched. Clara Code creates a new installation identity. See the [upgrade notes](../cloud/upgrades.md) for existing device names, settings and links.

## Tool behavior

Cloud lists each available device by name, platform, shell, home directory and stable ID. File tools and `exec_command` accept `device://ID/absolute/path` or `device://ID/C:/Users/name` on Windows. The device home is a useful starting directory. Paths follow the current OS user's filesystem permissions. There is no folder registration step.

Use `pwd` with a device URI to switch the working directory for later tools. An explicit `local:///mnt` switches back to Cloud. Use `copy` to transfer files between workspaces. When a device goes offline, pending requests end and Cloud does not replay them on reconnect.

See the [Cloud protocol and proxy notes](../cloud/api.md#desktop-connections) for deployment details.
