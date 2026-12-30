#!/usr/bin/env bash
set -euo pipefail

: "${REGISTRY:?}" "${OWNER:?}" "${PUBLISH_USER:?}" "${PUBLISH_TOKEN:?}" "${VERSION:?}"
: "${API_URL:?}" "${API_TOKEN:?}" "${GITHUB_REPOSITORY:?}" "${GITHUB_SERVER_URL:?}" "${GITHUB_SHA:?}"
registry="${REGISTRY#https://}"
registry="${registry%/}"
service="${1:?}"
context="${2:?}"
repository="$registry/${OWNER,,}/clara-$service"
image="$repository:$VERSION"
latest="$repository:latest"

export DOCKER_CONFIG
DOCKER_CONFIG="$(mktemp -d)"
trap 'rm -r -- "$DOCKER_CONFIG"' EXIT
printf '%s' "$PUBLISH_TOKEN" | docker login "$registry" --username "$PUBLISH_USER" --password-stdin

cache_args=()
if [[ "${DOCKER_BUILDKIT:-1}" != 0 ]] && docker buildx version >/dev/null 2>&1; then
  cache_args=(--build-arg BUILDKIT_INLINE_CACHE=1 --cache-from "type=registry,ref=$latest")
fi

build_args=(
  --pull --platform linux/amd64 --tag "$image"
  --build-arg "BASE_IMAGE=${BASE_IMAGE:-debian:bookworm-slim}"
  --label "org.opencontainers.image.source=$GITHUB_SERVER_URL/$GITHUB_REPOSITORY"
  --label "org.opencontainers.image.revision=$GITHUB_SHA"
  --label "org.opencontainers.image.version=$VERSION"
)
if ! docker build "${build_args[@]}" "${cache_args[@]}" "$context" 2>&1 | tee "$DOCKER_CONFIG/build.log"; then
  grep -Fq 'failed to restore cached image' "$DOCKER_CONFIG/build.log" || exit 1
  echo "Docker could not restore a cached layer. Rebuilding without cache."
  docker build "${build_args[@]}" --no-cache "$context"
fi
test "$(docker image inspect --format '{{.Os}}/{{.Architecture}}' "$image")" = linux/amd64
if [[ "$service" == container ]]; then
  test "$(docker run --rm --platform linux/amd64 "$image" --version)" = "Clara Container $VERSION"
fi
image_id="$(docker image inspect --format '{{.Id}}' "$image")"

publish() {
  docker push "$1"
  docker pull --platform linux/amd64 "$1"
  test "$(docker image inspect --format '{{.Id}}' "$1")" = "$image_id"
}

publish "$image"
head="$(curl --fail --silent --show-error --retry 3 --header "Authorization: token $API_TOKEN" \
  "${API_URL%/}/repos/$GITHUB_REPOSITORY/branches/master" | jq -er '.commit.sha // .commit.id')"
if [[ "$head" == "$GITHUB_SHA" ]]; then
  docker image tag "$image" "$latest"
  publish "$latest"
else
  echo "A newer commit is on master. Keeping the existing latest tag."
fi
