# Changelog

## Unreleased

- Clara Cloud and Clara Code build as separate executables from this repository. Both use the shared Go packages for model providers, agent execution, and tools.
- Clara Cloud can run with a deterministic demo model and provides an installable web app.
- Clara Code can run as a terminal coding assistant or connect to an editor over ACP stdio.
- The Cloud web build provides the corresponding source for the Liberation Sans fonts used in PDF previews.
- Cloud startup uses the current Ent schema and skips data conversions from older prereleases.
- The build uses Go 1.27.4 and updated HTTP, compression, and spreadsheet dependencies.
