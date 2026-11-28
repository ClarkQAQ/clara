#!/usr/bin/env bash
set -euo pipefail

scripts=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
test_root=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/clara-cloud-deploy-test.XXXXXX")
trap 'find "$test_root" -type f -exec rm -- {} +; find "$test_root" -depth -type d -exec rmdir -- {} \;' EXIT
bin="$test_root/bin"
mkdir -- "$bin"
export PATH="$bin:$PATH"
export TEST_ROOT="$test_root"
export CONTAINER_IMAGE=registry.example.invalid/owner/clara-cloud
export VERSION=r1.g123456789abc
export IMAGE_ID=sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
export DEPLOY_HOST=ssh.example.invalid
export DEPLOY_PORT=2222
export DEPLOY_USER=deploy-user
export DEPLOY_PATH="$test_root/deploy with quote'"
export DEPLOY_URL="https://example.invalid/?probe=it's-healthy"
export DEPLOY_SSH_PRIVATE_KEY=test-private-key
export DEPLOY_KNOWN_HOSTS=test-host-key
export TEST_PREVIOUS=clara-cloud-release:sha256-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
candidate="clara-cloud-release:sha256-${IMAGE_ID#sha256:}"
unreleased=clara-cloud:unreleased
mkdir -p -- "$DEPLOY_PATH/data"
touch -- "$DEPLOY_PATH/compose.yaml" "$DEPLOY_PATH/.env"

cat > "$bin/docker" <<'STUB'
#!/usr/bin/env bash
set -euo pipefail
case "$1 ${2:-}" in
  'image inspect')
    if [[ $5 == "$CONTAINER_IMAGE:$VERSION" ]]; then
      if [[ -e $TEST_ROOT/load && $TEST_MODE == wrong-image ]]; then
        printf 'sha256:%064d\n' 0
      else
        printf '%s\n' "$IMAGE_ID"
      fi
    else
      printf 'sha256:%s\n' "${5#clara-cloud-release:sha256-}"
    fi
    ;;
  'image tag')
    [[ $3 == "$IMAGE_ID" && $4 == "clara-cloud-release:sha256-${IMAGE_ID#sha256:}" ]]
    ;;
  'image save')
    [[ $3 == "$CONTAINER_IMAGE:$VERSION" ]]
    printf 'image archive\n'
    ;;
  'image load')
    [[ $(gzip -d) == 'image archive' ]]
    touch "$TEST_ROOT/load"
    ;;
  'compose version')
    ;;
  'compose --file')
    [[ $3 == compose.yaml && $4 == --project-name && $5 == clara-cloud && $6 == --env-file && $7 == .release.env ]]
    shift 7
    case "$1 ${2:-}" in
      'config --services') printf 'clara-cloud\n' ;;
      'config --images') printf '%s\n' "$CLARA_CLOUD_IMAGE" ;;
      'up --detach')
        [[ "$*" == 'up --detach --no-build --no-deps --pull never --wait --wait-timeout 60 clara-cloud' ]]
        printf '%s\n' "$CLARA_CLOUD_IMAGE" >> "$TEST_ROOT/up"
        printf '%s\n' "$CLARA_CLOUD_IMAGE" > "$TEST_ROOT/running"
        ;;
      'ps --status')
        [[ "$*" == 'ps --status running --quiet clara-cloud' ]]
        printf 'container\n'
        ;;
      'rm --stop')
        [[ "$*" == 'rm --stop --force clara-cloud' ]]
        rm -- "$TEST_ROOT/running"
        touch "$TEST_ROOT/removed"
        ;;
      *) exit 1 ;;
    esac
    ;;
  'inspect --type')
    running=$(cat "$TEST_ROOT/running")
    health=healthy
    if [[ $running != "$TEST_PREVIOUS" && $TEST_MODE == unhealthy ]]; then
      health=unhealthy
    fi
    printf 'sha256:%s %s\n' "${running#clara-cloud-release:sha256-}" "$health"
    ;;
  *) exit 1 ;;
esac
STUB

cat > "$bin/ssh" <<'STUB'
#!/usr/bin/env bash
set -euo pipefail
[[ " $* " == *' -o StrictHostKeyChecking=yes '* && " $* " == *' -o IdentityFile=none '* ]]
[[ " $* " == *" -p $DEPLOY_PORT -l $DEPLOY_USER -- $DEPLOY_HOST "* ]]
[[ $SSH_AUTH_SOCK == test-agent ]]
while [[ $1 != -- ]]; do
  if [[ $1 == UserKnownHostsFile=* ]]; then
    known_hosts=${1#UserKnownHostsFile=\"}
    known_hosts=${known_hosts%\"}
    [[ $(cat "$known_hosts") == test-host-key ]]
  fi
  shift
done
[[ -n ${known_hosts:-} ]]
bash -c "$3"
STUB

cat > "$bin/ssh-agent" <<'STUB'
#!/usr/bin/env bash
set -euo pipefail
case $1 in
  -s) printf 'export SSH_AUTH_SOCK=test-agent\n' ;;
  -k) touch "$TEST_ROOT/agent-stopped" ;;
  *) exit 1 ;;
esac
STUB

cat > "$bin/ssh-add" <<'STUB'
#!/usr/bin/env bash
set -euo pipefail
[[ $1 == - && $(cat) == test-private-key && $SSH_AUTH_SOCK == test-agent ]]
STUB

cat > "$bin/curl" <<'STUB'
#!/usr/bin/env bash
set -euo pipefail
[[ ${!#} == "$DEPLOY_URL" ]]
if [[ $TEST_MODE == no-route ]]; then
  printf '404'
  exit 22
fi
printf '200'
STUB

cat > "$bin/sleep" <<'STUB'
#!/usr/bin/env bash
exit 0
STUB

cat > "$bin/flock" <<'STUB'
#!/usr/bin/env bash
[[ $* == '-w 180 9' ]]
STUB
chmod +x "$bin/"*

fail() {
  printf 'Deployment test failed: %s\n' "$1" >&2
  cat -- "$test_root/output" >&2
  exit 1
}

run_case() {
  export TEST_MODE=$1
  local previous=$2
  local expected_status=$3
  local status=0
  local file

  for file in load running up removed agent-stopped; do
    if [[ -e $test_root/$file ]]; then
      rm -- "$test_root/$file"
    fi
  done
  printf 'CLARA_CLOUD_IMAGE=%s\n' "$previous" > "$DEPLOY_PATH/.release.env"
  bash "$scripts/deploy.sh" > "$test_root/output" 2>&1 || status=$?
  [[ $status == "$expected_status" ]] || fail "unexpected status for $TEST_MODE"
  [[ -e $test_root/agent-stopped ]] || fail 'ssh-agent was not stopped'
  if grep -Fq -e "$DEPLOY_URL" -e "$DEPLOY_HOST" -e "$DEPLOY_SSH_PRIVATE_KEY" "$test_root/output"; then
    fail 'deployment details appeared in the log'
  fi
}

assert_release() {
  [[ $(cat "$DEPLOY_PATH/.release.env") == "CLARA_CLOUD_IMAGE=$1" ]] || fail 'unexpected release state'
}

run_case success "$unreleased" 0
assert_release "$candidate"
[[ $(cat "$test_root/running") == "$candidate" ]] || fail 'the candidate was not started'

run_case wrong-image "$TEST_PREVIOUS" 1
assert_release "$TEST_PREVIOUS"
[[ ! -e $test_root/up ]] || fail 'an unverified image was applied'

run_case no-route "$unreleased" 1
assert_release "$unreleased"
[[ -e $test_root/removed && -d $DEPLOY_PATH/data ]] || fail 'first deployment cleanup did not preserve data'

run_case no-route "$TEST_PREVIOUS" 1
assert_release "$TEST_PREVIOUS"
[[ $(cat "$test_root/running") == "$TEST_PREVIOUS" ]] || fail 'HTTPS failure did not restore the previous image'

run_case unhealthy "$TEST_PREVIOUS" 1
assert_release "$TEST_PREVIOUS"
[[ $(cat "$test_root/running") == "$TEST_PREVIOUS" ]] || fail 'unhealthy container did not restore the previous image'

printf 'Deployment scenarios passed\n'
