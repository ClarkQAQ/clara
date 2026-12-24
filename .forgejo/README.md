# Forgejo publishing

Push to `master` or run [Publish Clara Code and Cloud](workflows/release.yml) manually on `master`. Both jobs use `r<commit count>.g<12-character commit hash>` from the full Git history.

- **Clara Code** publishes six archives and `SHA256SUMS` to the [Generic registry](https://forgejo.gulugulu.moe/gulugulu/-/packages) under `clara-code`. See the [installation guide](../docs/code/installation.md) for archive names and verification. A retry checks existing files byte for byte before continuing.
- **Clara Cloud** publishes a `linux/amd64` image to the same owner's Container registry. The workflow updates `latest` only while the commit is still the tip of `master`.

## Actions settings

Set the `PUBLISH_TOKEN` secret to a personal access token with `write:package` from an account that can publish to the repository owner's namespace. Both jobs use this secret. Docker login takes the username from `forgejo.actor`.

Forgejo 17 scopes the [automatic token](https://forgejo.org/docs/v17.0/user/actions/basic-concepts/#automatic-token) to the repository. The workflow uses it to check the tip of `master`. The [package registry](https://forgejo.org/docs/v17.0/user/packages/#access-restrictions) checks write access against the user or organization that owns the packages.

The `default` runner needs Linux, Bash, Git, GNU coreutils, GNU tar, gzip, zip, unzip and curl. Cloud also needs x86-64, Node.js for Vite, jq and Docker. Set `RUNNER_LABEL` to run Cloud on a separate runner or `BASE_IMAGE` to override `debian:bookworm-slim`.

Enable the runner cache to reuse Go modules and compiled packages. Cloud caches Bun downloads, including Buf, separately from `web/dist`. Changes to `web/`, `proto/`, `buf.yaml`, the web build script or the Bun version invalidate the compiled WebUI.

BuildKit imports the inline cache from `latest`. The legacy Docker builder reuses the daemon's local layers. If Docker reports a cached image restoration failure, the workflow rebuilds without the cache before pushing.
