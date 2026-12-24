# Changelog

See [GitHub Releases](https://github.com/ClarkQAQ/clara/releases) for published builds and [Upgrading Cloud](docs/cloud/upgrades.md) for backup and migration steps.

## Unreleased

### Clara Cloud

- Deploy the web app and service with the bundled [Compose example](compose.yaml). The data volume keeps service keys, SQLite and files across container replacements.
- Install the web app on supported devices. For local development, start the server with `--demo` to use the deterministic test model.
- The web build includes corresponding source for the Liberation Sans fonts used in PDF previews.
- Startup uses the current Ent schema. Older prerelease layouts require a [fresh database and administration import](docs/cloud/upgrades.md#start-the-new-release).

### Clara Code

- Run the coding assistant in a terminal or connect an editor over ACP stdio.

### Build and documentation

- Cloud and Code build as separate executables using shared Go packages for model providers, agent execution and tools.
- The build updates Go and the HTTP, compression and spreadsheet dependencies. See [go.mod](go.mod) for the current toolchain version.
- The [English](README.md) and [Simplified Chinese](README.zh-CN.md) homepages link to the new [documentation index](docs/README.md).
