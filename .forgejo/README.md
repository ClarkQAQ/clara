# Publish Clara on Forgejo

The [release workflow](workflows/release.yml) runs on pushes to `master` or a manual run on that branch. All three products use the same version, `r<commit count>.g<12-character commit hash>`, derived from full Git history.

| Artifact | Destination | Retry behavior |
| --- | --- | --- |
| Clara Code | Six [platform archives](../docs/code/installation.md#github-releases-and-forgejo-packages) and `SHA256SUMS` under `clara-code` in the [Generic registry](https://forgejo.gulugulu.moe/gulugulu/-/packages) | Compare existing files byte for byte before continuing. |
| Clara Container | [`forgejo.gulugulu.moe/gulugulu/clara-container`](../docs/cloud/containers.md#connect-an-independent-node) for `linux/amd64` | Update `latest` only if the revision is still the tip of `master`. |
| Clara Cloud | `forgejo.gulugulu.moe/gulugulu/clara-cloud` for `linux/amd64` | Update `latest` only if the revision is still the tip of `master`. |

## Configure Actions

1. Set the `PUBLISH_TOKEN` secret to a personal access token with `write:package` from an account that can publish in the owner's namespace. All publishing jobs use it. Docker login uses `forgejo.actor` as the username.
2. Provide a `default` Linux runner with Bash, Git, GNU coreutils, GNU tar, gzip, zip, unzip and curl.
3. Both image jobs need an x86-64 Linux runner with Docker, jq and curl. Cloud also needs Node.js for Vite. Select another runner with `RUNNER_LABEL` or change the default `debian:bookworm-slim` with `BASE_IMAGE`.

The workflow checks the branch tip with Forgejo 17's [repository-scoped automatic token](https://forgejo.org/docs/v17.0/user/actions/basic-concepts/#automatic-token). The [package registry](https://forgejo.org/docs/v17.0/user/packages/#access-restrictions) checks publishing access against the package owner.

## Understand rebuilds

Enable runner caching for Go modules and compiled packages. Cloud caches Bun downloads, including Buf, independently of `web/dist`. Changes to the web tree, Protobuf contracts, `buf.yaml`, build script or Bun version invalidate compiled web assets.

BuildKit imports inline layers from `latest`. The legacy Docker builder uses daemon-local layers. If cached image restoration fails, the workflow retries the build without that cache before publishing.
