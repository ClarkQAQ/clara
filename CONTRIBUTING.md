# Contribute to Clara

[Open an issue](https://github.com/ClarkQAQ/clara/issues) for a bug or feature request. Include the product and interface, version or commit, operating system and relevant configuration. For a bug, add the smallest steps that reproduce it, the expected result and what happened. For vulnerabilities, use [private reporting](SECURITY.md).

## Set up a checkout

Use the Go version in [go.mod](go.mod) or newer. From the repository root, run `sh scripts/verify-go-modules.sh`. For Cloud's web app and RPC generation, also run `(cd web && bun install --frozen-lockfile)`.

| Working on | Start here | Check before submitting |
| --- | --- | --- |
| Cloud service | [Local setup](docs/cloud/README.md#local-setup) | [Package tests and vet](docs/cloud/development.md#verification) with temporary data |
| Web app | [Development servers](docs/cloud/development.md#run-the-development-servers) · [Design](DESIGN.md) | Build the app and inspect the affected interactions and viewport sizes in a browser |
| Code, ACP or shared Go packages | [Code development](docs/code/development.md) | `sh scripts/check-code.sh` and the applicable terminal checks |
| API or storage | [Contracts](proto/cloud/v1) · [Cloud schema](ent/cloud/schema) · [Code schema](ent/code/schema) | Regenerate affected outputs and test clients and storage paths |
| Documentation | [Documentation index](docs/README.md) | Check links, anchors and examples. Keep [English](README.md) and [Simplified Chinese](README.zh-CN.md) homepages aligned. |

Cloud and Code share the [agent runtime](docs/code/core.md). Check both clients when a change affects shared behavior. The [repository guidelines](AGENTS.md) describe package ownership and additional checks.

## Open a pull request

Keep the change focused. Explain the user-visible result, link the issue and describe the tests or manual checks you ran. Include matching docs and generated outputs. Keep local configuration, test data and verification screenshots out of the repository and pull request.
