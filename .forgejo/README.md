# Forgejo publishing

Push to `master` or run [Publish Clara Code and Cloud](workflows/release.yml) manually on `master`. Both jobs use `r<commit count>.g<12-character commit hash>` from the full Git history.

- **Clara Code** publishes six archives and `SHA256SUMS` to the [Generic registry](https://forgejo.gulugulu.moe/gulugulu/-/packages) under `clara-code`. See the [installation guide](../docs/code/installation.md) for archive names and verification. A retry checks existing files byte for byte before continuing.
- **Clara Cloud** publishes a `linux/amd64` image to the same owner's Container registry. The workflow updates `latest` only while the commit is still the tip of `master`.

## Actions settings

| Type | Name | Value |
| --- | --- | --- |
| Variable | `PUBLISH_URL` | Forgejo origin, e.g. `https://forgejo.gulugulu.moe` |
| Variable | `PUBLISH_OWNER` | Package owner, e.g. `gulugulu` |
| Variable | `PUBLISH_USER` | Forgejo login for the registry token |
| Secret | `PUBLISH_TOKEN` | Token with package read and write access for the owner |
| Variable | `RUNNER_LABEL` | Linux x86-64 runner with Docker |
| Variable | `CHECKOUT_ACTION` | Checkout action for the image runner, e.g. `actions/checkout@v4` |
| Variable | `SETUP_GO_ACTION` | Go setup action, e.g. `actions/setup-go@v5` |
| Variable | `SETUP_BUN_ACTION` | Bun setup action, e.g. `https://github.com/oven-sh/setup-bun@v2` |
| Variable | `BUN_VERSION` | Bun version, e.g. `1.4.4` |
| Variable | `PROTOC_URL` | Linux x86-64 [protoc archive](https://github.com/protocolbuffers/protobuf/releases/download/v36.2/protoc-36.2-linux-x86_64.zip) |
| Variable | `PROTOC_SHA256` | SHA-256 of that archive, `121f6c7afe1d4d0e3ea6aab9432038599250134cbf4474cb1167d2c7decd4278` for the linked build |
| Variable | `BASE_IMAGE` | Optional Debian base image for Cloud. Defaults to `debian:bookworm-slim` |

The `default` runner resolves the version and cross-compiles Code. It needs Linux, Bash, Git, GNU coreutils, GNU tar, gzip, zip, unzip and curl. The Cloud runner also needs jq and access to the Docker daemon.

Enable the runner cache to reuse Go modules and compiled packages. The Cloud job caches Bun downloads and the verified protoc archive separately from `web/dist`. Changes to the web or proto tree, the web build script, Bun version or protoc digest invalidate the compiled WebUI.

BuildKit imports the inline cache from `latest`. The legacy Docker builder reuses the daemon's local layers. If Docker reports a cached image restoration failure, the workflow rebuilds without the cache before pushing.
