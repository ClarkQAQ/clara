#!/usr/bin/env bash
set -euo pipefail
umask 077

fail() {
  printf '[deploy] %s\n' "$*" >&2
  exit 1
}

cd -- "$1" 2>/dev/null || fail 'Deployment directory is unavailable'
archive_image=$2
image_id=$3
health_url=$4
service=clara
latest_image="${archive_image%:*}:latest"
rollback_image=clara-cloud-release:rollback

exec 9>>.deploy.lock
flock -w 180 9 || fail 'Timed out waiting for the deployment lock'

compose_base=(docker compose --project-name "$service" --env-file /dev/null --file compose.yaml)
configured_services=$("${compose_base[@]}" config --services 2>/dev/null) || fail 'Invalid Compose configuration'
[[ $configured_services == "$service" ]] || fail 'Expected a single Clara Cloud service'
configured_image=$("${compose_base[@]}" config --images 2>/dev/null) || fail 'Invalid Compose image configuration'
[[ $configured_image == "$latest_image" ]] || fail 'Compose must use the published image with the latest tag'

compose() {
  "${compose_base[@]}" --file - "$@" <<'YAML'
services:
  clara:
    environment:
      BILLING_CURRENCY: CNY
      LISTEN: "0.0.0.0:8080"
    healthcheck:
      test: [CMD, curl, --fail, --silent, --show-error, "http://127.0.0.1:8080/api/health"]
      interval: 5s
      timeout: 3s
      retries: 10
YAML
}

inspect_image_id() {
  docker image inspect --format '{{.Id}}' "$1" 2>/dev/null
}

actual_id=$(inspect_image_id "$archive_image") || fail 'Transferred image is missing'
[[ $actual_id == "$image_id" ]] || fail 'Transferred image ID does not match the release'

previous_container=$(compose ps --all --quiet "$service" 2>/dev/null) || fail 'Could not inspect the existing Compose container'
previous_id=
if [[ -n $previous_container ]]; then
  previous_id=$(docker inspect --type container --format '{{.Image}}' "$previous_container" 2>/dev/null) ||
    fail 'Could not identify the previous container image'
fi
rollback_id=$previous_id
if [[ -z $rollback_id ]]; then
  rollback_id=$(inspect_image_id "$latest_image") || rollback_id=
fi
if [[ -n $rollback_id ]]; then
  docker image tag "$rollback_id" "$rollback_image" 2>/dev/null || fail 'Could not pin the previous image'
fi

apply_release() {
  local expected_id=$1
  local container
  local running
  compose up --detach --no-build --no-deps --pull never --wait --wait-timeout 60 "$service" >/dev/null 2>&1 || return 1
  container=$(compose ps --status running --quiet "$service" 2>/dev/null) || return 1
  [[ -n $container ]] || return 1
  running=$(docker inspect --type container --format '{{.Image}} {{.State.Health.Status}}' "$container" 2>/dev/null) || return 1
  [[ $running == "$expected_id healthy" ]]
}

wait_for_https() {
  local attempt
  local status
  for ((attempt = 1; attempt <= 12; attempt++)); do
    if status=$(curl --proto '=https' --silent --fail --max-time 3 --output /dev/null --write-out '%{http_code}' -- "$health_url" 2>/dev/null) &&
      [[ $status == 200 ]]; then
      return 0
    fi
    if ((attempt < 12)); then
      sleep 2
    fi
  done
  return 1
}

switching=0
recover() {
  if ((!switching)); then
    return 0
  fi
  if [[ -n $previous_id ]]; then
    if docker image tag "$rollback_image" "$latest_image" 2>/dev/null && apply_release "$previous_id"; then
      printf '[deploy] Restored the previous healthy container\n' >&2
    else
      printf '[deploy] Could not restore the previous healthy container\n' >&2
    fi
    return 0
  fi

  if compose rm --stop --force "$service" >/dev/null 2>&1; then
    printf '[deploy] Cleaned up the failed first release\n' >&2
  else
    printf '[deploy] Could not remove the failed first-release container\n' >&2
  fi
  if [[ -n $rollback_id ]]; then
    docker image tag "$rollback_image" "$latest_image" 2>/dev/null ||
      printf '[deploy] Could not restore the previous local latest tag\n' >&2
  elif [[ $(inspect_image_id "$latest_image") == "$image_id" ]]; then
    docker image rm "$latest_image" >/dev/null 2>&1 ||
      printf '[deploy] Could not remove the failed local latest tag\n' >&2
  fi
}
trap recover EXIT
trap 'exit 1' HUP INT TERM

switching=1
docker image tag "$image_id" "$latest_image" 2>/dev/null || fail 'Could not set the local latest tag'
apply_release "$image_id" || fail 'Compose did not produce a healthy container with the verified image'
wait_for_https || fail 'The HTTPS route did not become healthy'
switching=0
printf '[deploy] Verified the running image and HTTPS route\n'
