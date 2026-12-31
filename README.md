<h1 align="center">
  <img src="docs/images/clara-logo.png" alt="Clara" width="284">
</h1>

<p align="center">
  <a href="https://github.com/ClarkQAQ/clara/releases/latest"><img src="https://img.shields.io/github/v/release/ClarkQAQ/clara?sort=date&amp;label=&amp;logo=github&amp;color=dc719b" alt="Latest release"></a>
  <a href="https://github.com/ClarkQAQ/clara/actions/workflows/release.yml"><img src="https://img.shields.io/github/actions/workflow/status/ClarkQAQ/clara/release.yml?label=build" alt="Build status"></a>
  <a href="https://github.com/ClarkQAQ/clara/stargazers"><img src="https://img.shields.io/github/stars/ClarkQAQ/clara?style=flat&amp;label=%E2%98%85" alt="GitHub Stars"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue" alt="MIT License"></a>
  <a href="compose.yaml"><img src="https://img.shields.io/badge/Clara_Cloud-Docker-2584d8?logo=docker&amp;logoColor=white" alt="Clara Cloud · Docker"></a>
  <a href="docs/code/installation.md"><img src="https://img.shields.io/badge/Clara_Code-macOS_%7C_Windows_%7C_Linux-8566be" alt="Clara Code · macOS, Windows, Linux"></a>
</p>

<p align="center">
  <strong>English</strong> · <a href="README.zh-CN.md">简体中文</a>
  &nbsp; | &nbsp;
  <a href="#features">Features</a> ·
  <a href="docs/README.md">Docs</a> ·
  <a href="https://github.com/ClarkQAQ/clara/issues">Issues</a>
</p>

<h2 align="center">A personal AI agent for everyday life, work, and code</h2>

<p align="center">
  Clara keeps you company and remembers the little things, like how you take your tea.<br>
  Ask her to turn notes into a weekly report, track down a bug, or build and test a feature.
</p>

<h3 align="center">
  <a href="#deploy-clara-cloud">Deploy Cloud</a> &nbsp;·&nbsp;
  <a href="#install-clara-code">Install Code →</a>
</h3>

<p align="center">
  <a href="docs/images/clara-overview.png"><img src="docs/images/clara-overview.png" width="100%" alt="Clara Cloud charts build times and sends a sunset to your phone while Clara Code runs the player tests"></a>
</p>

## Features

[Clara Cloud](docs/cloud/README.md) is a self-hosted workspace for conversations, files, and automations. [Clara Code](docs/code/README.md) works in your terminal or editor. Use either on its own, or [connect them](#use-cloud-and-code-together) to work on your computer from Cloud.

<table>
  <tr>
    <td width="50%" valign="middle">
      <h3>A companion who checks in</h3>
      <p>Tell Clara about tomorrow’s demo. She might check in afterward to ask how it went. Pick up the same conversation on the web, Telegram, or WeChat.</p>
      <p><a href="docs/cloud/usage.md#heartbeat">Check-ins</a> · <a href="docs/cloud/usage.md#chat-channels">Chat apps →</a></p>
    </td>
    <td width="50%" valign="middle">
      <a href="docs/cloud/images/companion.png"><img src="docs/cloud/images/companion.png" width="100%" alt="Clara asks how the demo went, jokes about the Skip Intro button, and sends a milk tea sticker"></a>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="middle">
      <h3>Personal memory</h3>
      <p>Strawberry milk tea, 30% sugar, no ice. Clara can remember your preferences and look up past decisions in project notes. Read, edit, or delete either kind of memory.</p>
      <p><a href="docs/cloud/usage.md#instructions-and-memory">Manage memory →</a></p>
    </td>
    <td width="50%" valign="middle">
      <a href="docs/cloud/images/memory.png"><img src="docs/cloud/images/memory.png" width="100%" alt="The editable memory file with drink preferences, routines, and code review notes"></a>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="middle">
      <h3>Interactive charts and pages</h3>
      <p>Did caching speed up the build? Give Clara a week of timings and explore the chart in chat. She can also build a small interactive page you can run and download.</p>
      <p><a href="docs/cloud/usage.md#interactive-replies">Interactive replies</a> · <a href="docs/cloud/usage.md#attach-and-find-files">Files →</a></p>
    </td>
    <td width="50%" valign="middle">
      <a href="docs/cloud/images/demo.png"><img src="docs/cloud/images/demo.png" width="100%" alt="Clara Cloud charts the change in build time after caching was added on Wednesday"></a>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="middle">
      <h3>Write together</h3>
      <p>Turn a conversation into release notes. Ask Clara to tighten the draft and add a test checklist. Invite your teammates to edit the page with you.</p>
      <p><a href="docs/cloud/usage.md#sharing-and-document-collaboration">Pages and collaboration →</a></p>
    </td>
    <td width="50%" valign="middle">
      <a href="docs/cloud/images/shared-page.png"><img src="docs/cloud/images/shared-page.png" width="100%" alt="A shared page with release notes, a test results table, and a draft request to Clara"></a>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="middle">
      <h3>Scheduled tasks and inboxes</h3>
      <p>Ask for a project recap every Friday or a reminder to close the laptop at ten. Clara can also act when an email or webhook arrives.</p>
      <p><a href="docs/cloud/usage.md#automations">Automations</a> · <a href="docs/cloud/usage.md#send-an-http-event">HTTP events →</a></p>
    </td>
    <td width="50%" valign="middle">
      <a href="docs/cloud/images/automations.png"><img src="docs/cloud/images/automations.png" width="100%" alt="The Friday recap schedule, instructions, and a completed run alongside an inbox for release events"></a>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="middle">
      <h3>Find the bug</h3>
      <p>Why does the queue accept duplicate jobs? Ask Clara Code in your terminal or editor. She can show you the faulty lookup and suggest a regression test.</p>
      <p><a href="docs/code/usage.md">Terminal</a> · <a href="docs/code/acp.md">Editor integration →</a></p>
    </td>
    <td width="50%" valign="middle">
      <a href="docs/code/images/demo.png"><img src="docs/code/images/demo.png" width="100%" alt="Clara Code finds a queue that looks up jobs by name but stores them by ID"></a>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="middle">
      <h3>Build and test a feature</h3>
      <p>Ask Clara to add a Skip Intro button to her own demo. Approve the plan, follow the edits and test run, then review the diff before you commit.</p>
      <p><a href="docs/code/usage.md#agent-and-plan-modes">Plan mode</a> · <a href="docs/code/usage.md#files">Working with files →</a></p>
    </td>
    <td width="50%" valign="middle">
      <a href="docs/code/images/skip-intro.png"><img src="docs/code/images/skip-intro.png" width="100%" alt="Clara Code implements Skip Intro and runs three passing playback tests"></a>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="middle">
      <h3>Reach your computer from your phone</h3>
      <p>“Can you send me that sunset photo from my Mac?” Run <code>clara-code device</code> at home and ask in Cloud. Clara can find the photo and send it back in chat.</p>
      <p><a href="docs/device-agent/README.md">Connect a computer →</a></p>
    </td>
    <td width="50%" valign="middle">
      <a href="docs/cloud/images/connected-device.jpg"><img src="docs/cloud/images/connected-device.jpg" width="100%" alt="Clara returns the sunset image she retrieved from a connected Mac"></a>
    </td>
  </tr>
</table>

## Quick start

### Deploy Clara Cloud

Use Docker Compose on a host that can run `linux/amd64` images. From the repository root or the directory where you saved [compose.yaml](compose.yaml), start Cloud.

```sh
docker compose up -d
```

Open [localhost:8080](http://localhost:8080). The first account you register becomes the administrator. No model key is needed to start Cloud.

The Compose example keeps SQLite, files, and service keys in one named volume. It initializes billing in CNY. To use a different currency, [set it before the first start](docs/cloud/README.md#deploy-with-docker-compose).

[Connect a model](docs/cloud/README.md#connect-your-first-model) · [Configure Cloud](docs/cloud/configuration.md) · [Run from source](docs/cloud/README.md#local-setup)

To [start a personal chat](docs/cloud/README.md#start-a-personal-chat), enable personal agent access for your account and open **Clara** in the sidebar. [Link Telegram or WeChat](docs/cloud/usage.md#chat-channels) to pick up the conversation on your phone.

### Install Clara Code

Download the archive for Linux, macOS, or Windows from [GitHub Releases](https://github.com/ClarkQAQ/clara/releases/latest). [Extract the executable](docs/code/installation.md), add it to your `PATH`, then start Code in a project directory.

```sh
clara-code
```

Choose **Configure a model provider** or **Sign in with Clara Cloud**. Try asking *“Where does this project handle incoming requests? Trace one request from the entry point to storage.”*

[Terminal commands](docs/code/usage.md) · [Configure a provider](docs/code/configuration.md) · [Connect an ACP editor](docs/code/acp.md)

### Use Cloud and Code together

Sign in to use your Cloud models in Code. For a remote server, use your instance URL. The optional second command lets Cloud agents work with files and run commands on this computer while the terminal stays open.

```sh
clara-code login http://localhost:8080
clara-code device
```

Over SSH, [choose Device code](docs/code/usage.md#using-clara-cloud) and open the Cloud link on your phone or computer. Check the code and approve without forwarding a port.

On Windows, you can also double-click `clara-code.exe` in File Explorer to connect from the system tray without opening a terminal. To disconnect and keep your login, quit from the tray or press Ctrl+C in the terminal. [Manage connected computers](docs/device-agent/README.md)

Try it from your phone while the device is connected. Mention the computer in Cloud and ask Clara to find a sunset photo in your Pictures folder, or read the Git diff in your project and draft release notes.

## Documentation and community

- [Cloud guides](docs/cloud/README.md) · [Code guides](docs/code/README.md) · [Upgrade Cloud](docs/cloud/upgrades.md)
- [HTTP and Connect APIs](docs/cloud/api.md) · [Shared Go packages](docs/code/core.md) · [Tool packages](docs/code/core.md#tool-packages)
- [Contribute](CONTRIBUTING.md) · [Customize a fork](docs/modules.md) · [Report an issue](https://github.com/ClarkQAQ/clara/issues) · [Report a vulnerability](SECURITY.md) · [Changelog](CHANGELOG.md)

## License

Clara is licensed under the [MIT License](LICENSE). Third-party components retain their own licenses.
