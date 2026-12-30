# Build Clara release artifacts

The [GitHub](../../.github/workflows/release.yml) and [Forgejo](../../.forgejo/workflows/release.yml) workflows use the same version for all three products.

| Product | Target | GitHub | Forgejo |
| --- | --- | --- | --- |
| Clara Code | Linux, macOS and Windows on amd64 and arm64 | Release archives and `SHA256SUMS` | `clara-code` Generic package |
| Clara Cloud | `linux/amd64` | `ghcr.io/clarkqaq/clara-cloud` | `forgejo.gulugulu.moe/gulugulu/clara-cloud` |
| Clara Container | `linux/amd64` | `ghcr.io/clarkqaq/clara-container` | `forgejo.gulugulu.moe/gulugulu/clara-container` |

## Local builds

Run these commands at the Clara repository root. They prepare archives and build local Docker images without publishing them. Use the Go version in [go.mod](../../go.mod). The Code archives also require Bash, Git, tar, gzip, zip, unzip and sha256sum.

```bash
export VERSION="r$(git rev-list --count HEAD).g$(git rev-parse --short=12 HEAD)"
bash scripts/release/build-code.sh dist/code
(set -euo pipefail; source scripts/release/code-assets.sh dist/code)
```

For an independent node, build the [node image](../../cmd/clara-container/Dockerfile) and check its embedded version on a host that runs Linux amd64 containers.

```bash
bash scripts/release/build-container.sh dist/container
docker build --platform linux/amd64 -t "clara-container:$VERSION" dist/container
docker run --rm --platform linux/amd64 "clara-container:$VERSION" --version
```

For Cloud, first [build the WebUI](../../docs/cloud/README.md#local-setup) in `web/dist`.

```bash
bash scripts/release/build-cloud.sh dist/cloud
docker build --platform linux/amd64 --build-arg BASE_IMAGE=debian:bookworm-slim \
  -t "clara-cloud:$VERSION" dist/cloud
```

## Image publishing

Each service has a separate Docker context, registry cache and concurrency group. The node uses an outbound connection and persists its working data under `/data`. See [node deployment](../../docs/cloud/containers.md#connect-an-independent-node).

Both contexts use the [Podkit](https://github.com/ClarkQAQ/podkit) module pinned in [go.mod](../../go.mod) and verified against [go.sum](../../go.sum). The build scripts disable Go workspaces and use `-mod=readonly`.

The [publisher](publish-image.sh) verifies the image platform, checks the node version, pushes the version tag and verifies the pulled image ID. Only the current tip of `master` updates `latest`.
