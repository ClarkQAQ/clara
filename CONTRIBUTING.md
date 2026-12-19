# Contributing to Clara

Use the repository's issue tracker for bug reports and feature requests. Include the affected product, version or commit, and any relevant platform or configuration details. For a potential vulnerability, follow the [security policy](SECURITY.md).

## Develop and test

- For Clara Code and the shared Go packages, follow the [Code development guide](docs/code/development.md) and run `sh scripts/check-code.sh` from the repository root.
- For Clara Cloud, follow the [local setup](docs/cloud/README.md#local-setup) and [verification guide](docs/cloud/development.md#verification). Use the demo model when testing flows that need a model response.
- For Web UI changes, follow the [design and interaction checks](DESIGN.md). Inspect screenshots of the affected areas yourself and describe what you checked in the pull request. Keep screenshots out of the project and pull request.

Keep pull requests focused. Describe the user-visible behavior, list the checks you ran, and link any related issue. Regenerate and include the affected outputs when changing Protobuf, Ent schemas, or session SQL.
