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
service=clara-cloud
state=.release.env
unreleased=clara-cloud:unreleased
pin_prefix=clara-cloud-release:sha256-
next_image="$pin_prefix${image_id#sha256:}"

exec 9>>.deploy.lock
flock -w 180 9 || fail 'Timed out waiting for the deployment lock'

compose() {
  local image=$1
  shift
  CLARA_CLOUD_IMAGE="$image" docker compose --file compose.yaml --project-name "$service" --env-file "$state" "$@"
}

configured_services=$(compose "$next_image" config --services 2>/dev/null) || fail 'Invalid Compose configuration'
[[ $configured_services == "$service" ]] || fail 'Expected a single Clara Cloud service'
configured_image=$(compose "$next_image" config --images 2>/dev/null) || fail 'Invalid Compose image configuration'
[[ $configured_image == "$next_image" ]] || fail 'Compose did not select the release image'

read_release() {
  local release
  IFS= read -r release < "$state" || return 1
  [[ $release == CLARA_CLOUD_IMAGE=* ]] || return 1
  printf '%s' "${release#CLARA_CLOUD_IMAGE=}"
}

previous_image=$(read_release) || fail 'Release state is unreadable'
if [[ $previous_image != "$unreleased" ]]; then
  [[ $previous_image == "$pin_prefix"* && ${previous_image#"$pin_prefix"} =~ ^[0-9a-f]{64}$ ]] ||
    fail 'Previous release image is invalid'
  previous_id="sha256:${previous_image#"$pin_prefix"}"
  actual_id=$(docker image inspect --format '{{.Id}}' "$previous_image" 2>/dev/null) ||
    fail 'Previous release image is missing'
  [[ $actual_id == "$previous_id" ]] || fail 'Previous release image ID does not match the release'
fi

actual_id=$(docker image inspect --format '{{.Id}}' "$archive_image" 2>/dev/null) ||
  fail 'Transferred image is missing'
[[ $actual_id == "$image_id" ]] || fail 'Transferred image ID does not match the release'
docker image tag "$image_id" "$next_image" 2>/dev/null || fail 'Could not pin the release image'

apply_release() {
  local image=$1
  local expected_id=$2
  local container
  local running
  compose "$image" up --detach --no-build --no-deps --pull never --wait --wait-timeout 60 "$service" >/dev/null 2>&1 || return 1
  container=$(compose "$image" ps --status running --quiet "$service" 2>/dev/null) || return 1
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

temporary_state=
switching=0
recover() {
  if [[ -n $temporary_state && -f $temporary_state ]]; then
    rm -- "$temporary_state"
  fi
  if ((!switching)) || [[ $(read_release) == "$next_image" && $previous_image != "$next_image" ]]; then
    return 0
  fi
  if [[ $previous_image == "$unreleased" ]]; then
    if compose "$next_image" rm --stop --force "$service" >/dev/null 2>&1; then
      printf '[deploy] Removed the failed first-release container\n' >&2
    else
      printf '[deploy] Could not remove the failed first-release container\n' >&2
    fi
  elif apply_release "$previous_image" "$previous_id"; then
    printf '[deploy] Restored the previous healthy container\n' >&2
  else
    printf '[deploy] Could not restore the previous healthy container\n' >&2
  fi
}
trap recover EXIT
trap 'exit 1' HUP INT TERM

switching=1
apply_release "$next_image" "$image_id" || fail 'Compose did not produce a healthy container with the verified image'
wait_for_https || fail 'The HTTPS route did not become healthy'
temporary_state=$(mktemp .release.env.XXXXXX)
printf 'CLARA_CLOUD_IMAGE=%s\n' "$next_image" > "$temporary_state"
mv -- "$temporary_state" "$state"
switching=0
printf '[deploy] Verified the running image and HTTPS route\n'
