# Clara Desktop

Clara Desktop runs on macOS and uses the Clara Cloud interface. Sign in to your Cloud deployment through the system browser. Desktop uses that account's model catalog, routing, and usage accounting.

## Build and open

On macOS 13 or later, install Xcode Command Line Tools, Go, Bun, and `protoc`. Run Wails from the repository root using the CLI version pinned in `go.mod`.

```sh
go tool wails3 package
open 'dist/Clara Desktop.app'
```

`go tool wails3 build` compiles Desktop and the Clara Code helper for the current architecture into `dist/desktop-build`. `package` creates the universal macOS app with both executables for Apple Silicon and Intel. Set `CLARA_DESKTOP_SIGN_IDENTITY` to use an installed signing identity. Packages use ad hoc signing by default.

Pass `DESKTOP_ARCH=arm64` or `DESKTOP_ARCH=amd64` to package one architecture. `OUTPUT_DIR` sets the package output directory. The packaging script also accepts these values as positional arguments.

## Work locations

Enter your Cloud deployment's URL and select **Sign in with browser**. Complete the login in the browser and approve the Desktop sign-in. The packaged app stores its Cloud session in macOS Keychain.

- **This computer** runs Clara Code and its tools in the selected project folder. Without a project, it uses a dedicated workspace in the local account profile. This device keeps the conversation history, which you can open from the chat header. Model requests use your Cloud deployment.
- **Cloud** runs the Agent in Clara Cloud. Choose an existing Cloud project above the new-chat composer or start without a project.
- **Connected devices** in the Cloud web interface lists computers signed in to the same Cloud account. Select a shared project folder to start a conversation on a device while Clara Desktop is running there.

New conversations use the account's Plan mode preference. The **Plan** control beside the add button changes the current conversation's mode. Approve a proposal to run it through verification. Stop the run to pause the plan and use **Continue plan** to resume it.

Use **Settings → App** to manage the menu bar item and whether Desktop keeps running after closing its window. The Dock or menu bar can reopen the window. Quitting the app disconnects it from Cloud and stops its local Agent.

## Local development

Follow the [Cloud setup guide](../cloud/README.md) to start the demo server. From the repository root, launch Desktop development against that server.

```sh
CLARA_DESKTOP_CLOUD=http://127.0.0.1:8080 go tool wails3 dev
```

Wails starts Vite on port 9245. Pass `-port 9250` to use another port. React and CSS changes hot-reload in the native window. Go changes rebuild the executables and restart the app. Press `Ctrl+C` to stop the development app and Vite.

The development profile is stored under `dist/desktop-dev/profile`. Its session file has owner-only permissions so the development app can reuse its login after a Go rebuild. Set `CLARA_DESKTOP_HOME` to use another profile. The packaged app uses `~/Library/Application Support/Clara Desktop` by default.
