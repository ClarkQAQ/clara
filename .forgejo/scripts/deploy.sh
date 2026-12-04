#!/usr/bin/env bash
set -euo pipefail

fail() {
  printf '[deploy] %s\n' "$*" >&2
  exit 1
}

decode_target_component() {
  local encoded=$1
  local hex decoded_char
  REPLY=
  while [[ $encoded == *%* ]]; do
    REPLY+=${encoded%%\%*}
    encoded=${encoded#*%}
    hex=${encoded:0:2}
    [[ $hex =~ ^[0-9A-Fa-f]{2}$ && $hex != 00 ]] || fail 'Invalid URL encoding in DEPLOY_TARGETS'
    printf -v decoded_char '%b' "\\x$hex"
    REPLY+=$decoded_char
    encoded=${encoded:2}
  done
  REPLY+=$encoded
}

if [[ -n ${DEPLOY_TARGETS:-} ]]; then
  target=${DEPLOY_TARGETS#"${DEPLOY_TARGETS%%[![:space:]]*}"}
  target=${target%"${target##*[![:space:]]}"}
  target_pattern='^ssh://([^/:@?#,]+)@(\[[A-Za-z0-9:%._-]+\]|[A-Za-z0-9%._-]+)(:([0-9]+))?(/[^?#,]*)$'
  [[ $target =~ $target_pattern ]] || fail 'DEPLOY_TARGETS must contain one SSH URL with a user and path'
  DEPLOY_USER=${BASH_REMATCH[1]}
  DEPLOY_HOST=${BASH_REMATCH[2]}
  DEPLOY_PORT=${BASH_REMATCH[4]:-22}
  DEPLOY_PATH=${BASH_REMATCH[5]}

  DEPLOY_HOST=${DEPLOY_HOST#\[}
  DEPLOY_HOST=${DEPLOY_HOST%\]}
  decode_target_component "$DEPLOY_USER"
  DEPLOY_USER=$REPLY
  decode_target_component "$DEPLOY_HOST"
  DEPLOY_HOST=$REPLY
  decode_target_component "$DEPLOY_PATH"
  DEPLOY_PATH=$REPLY
fi

for name in CONTAINER_IMAGE VERSION IMAGE_ID DEPLOY_HOST DEPLOY_PORT DEPLOY_USER DEPLOY_PATH DEPLOY_URL DEPLOY_SSH_PRIVATE_KEY DEPLOY_KNOWN_HOSTS; do
  [[ -n ${!name:-} ]] || fail "$name is required"
done

[[ $CONTAINER_IMAGE =~ ^[a-z0-9][a-z0-9._:/-]*$ ]] || fail 'Invalid image name'
[[ $VERSION =~ ^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$ ]] || fail 'Invalid image tag'
[[ $IMAGE_ID =~ ^sha256:[0-9a-f]{64}$ ]] || fail 'Invalid image ID'
[[ $DEPLOY_HOST =~ ^[A-Za-z0-9:][A-Za-z0-9:._-]*$ ]] || fail 'Invalid SSH host'
[[ $DEPLOY_PORT =~ ^[0-9]{1,5}$ ]] && ((10#$DEPLOY_PORT >= 1 && 10#$DEPLOY_PORT <= 65535)) || fail 'Invalid SSH port'
[[ $DEPLOY_USER =~ ^[A-Za-z_][A-Za-z0-9_.-]*$ ]] || fail 'Invalid SSH user'
[[ $DEPLOY_PATH == /* && $DEPLOY_PATH != / && $DEPLOY_PATH != *[[:cntrl:]]* ]] || fail 'Invalid deployment directory'
if [[ -n ${DEPLOY_EXPECTED_PATH:-} && $DEPLOY_PATH != "$DEPLOY_EXPECTED_PATH" ]]; then
  fail 'Deployment directory does not match DEPLOY_EXPECTED_PATH'
fi
[[ $DEPLOY_URL == https://?* && $DEPLOY_URL != *[[:space:][:cntrl:]]* ]] || fail 'Invalid HTTPS health check URL'

image="$CONTAINER_IMAGE:$VERSION"
actual_id=$(docker image inspect --format '{{.Id}}' "$image" 2>/dev/null) || fail 'Built image is missing'
[[ $actual_id == "$IMAGE_ID" ]] || fail 'Built image ID does not match the release'

umask 077
ssh_dir=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/clara-cloud-deploy.XXXXXX")
agent_started=0
cleanup() {
  if ((agent_started)); then
    ssh-agent -k >/dev/null 2>&1 || true
  fi
  if [[ -f $ssh_dir/known_hosts ]]; then
    rm -- "$ssh_dir/known_hosts"
  fi
  rmdir -- "$ssh_dir"
}
trap cleanup EXIT

printf '%s\n' "$DEPLOY_KNOWN_HOSTS" > "$ssh_dir/known_hosts"
agent_env=$(ssh-agent -s) || fail 'Could not start ssh-agent'
eval "$agent_env" >/dev/null
agent_started=1
printf '%s\n' "$DEPLOY_SSH_PRIVATE_KEY" | tr -d '\r' | ssh-add - >/dev/null 2>&1 || fail 'Could not load the deployment key into ssh-agent'
unset DEPLOY_SSH_PRIVATE_KEY DEPLOY_KNOWN_HOSTS

ssh_target=(
  ssh -F /dev/null -T
  -o BatchMode=yes
  -o StrictHostKeyChecking=yes
  -o UpdateHostKeys=no
  -o GlobalKnownHostsFile=/dev/null
  -o "UserKnownHostsFile=\"$ssh_dir/known_hosts\""
  -o IdentityFile=none
  -o ConnectTimeout=15
  -o ServerAliveInterval=15
  -o ServerAliveCountMax=3
  -o LogLevel=QUIET
  -p "$DEPLOY_PORT" -l "$DEPLOY_USER" -- "$DEPLOY_HOST"
)

shell_quote() {
  local value=${1//\'/\'\\\'\'}
  printf "'%s'" "$value"
}

path_arg=$(shell_quote "$DEPLOY_PATH")
image_arg=$(shell_quote "$image")
id_arg=$(shell_quote "$IMAGE_ID")
url_arg=$(shell_quote "$DEPLOY_URL")
remote_script="$(dirname -- "${BASH_SOURCE[0]}")/deploy-remote.sh"

"${ssh_target[@]}" "cd $path_arg && test -f compose.yaml && test -f .env && test -d data && docker compose version >/dev/null" 2>/dev/null ||
  fail 'SSH or remote deployment preflight failed'

printf '[deploy] Transferring the verified image\n'
docker image save "$image" 2>/dev/null | gzip -1 -n |
  "${ssh_target[@]}" 'docker image load >/dev/null 2>&1' ||
  fail 'Image transfer failed'

{
  printf 'set -- %s %s %s %s\n' "$path_arg" "$image_arg" "$id_arg" "$url_arg"
  cat "$remote_script"
} | "${ssh_target[@]}" 'bash -s' ||
  fail 'Remote deployment failed'
