#!/usr/bin/env bash
set -euo pipefail

scripts=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
test_root=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/clara-cloud-deploy-test.XXXXXX")
trap 'find "$test_root" -type f -exec rm -- {} +; find "$test_root" -depth -type d -exec rmdir -- {} \;' EXIT
bin="$test_root/bin"
mkdir -- "$bin"
export PATH="$bin:$PATH"
export TEST_ROOT="$test_root"
export CONTAINER_IMAGE=registry.example.invalid:5443/owner/clara-cloud
export VERSION=r1.g123456789abc
export IMAGE_ID=sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
export DEPLOY_HOST=ssh.example.invalid
export DEPLOY_PORT=2222
export DEPLOY_USER=deploy-user
export DEPLOY_PATH="$test_root/deploy with quote'"
export DEPLOY_URL="https://example.invalid/?probe=it's-healthy"
export DEPLOY_SSH_PRIVATE_KEY=test-private-key
export DEPLOY_KNOWN_HOSTS=test-host-key
export TEST_PREVIOUS=sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
export TEST_PRIOR_LATEST=sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc
export TEST_LATEST="$CONTAINER_IMAGE:latest"
export TEST_ROLLBACK="$CONTAINER_IMAGE:rollback"
mkdir -p -- "$DEPLOY_PATH/data"
base_compose=$(cat <<YAML
name: clara-cloud
services:
  clara-cloud:
    image: $TEST_LATEST
    healthcheck:
      test: [CMD, curl, --fail, "http://127.0.0.1:8080/api/health"]
YAML
)
base_env=EXISTING_SETTING=value
printf '%s\n' "$base_compose" > "$DEPLOY_PATH/compose.yaml"
printf '%s\n' "$base_env" > "$DEPLOY_PATH/.env"

cat > "$bin/docker" <<'STUB'
#!/usr/bin/env bash
set -euo pipefail
touch "$TEST_ROOT/docker-called"
case "$1 ${2:-}" in
  'image inspect')
    if [[ $5 == "$CONTAINER_IMAGE:$VERSION" ]]; then
      if [[ -e $TEST_ROOT/load && $TEST_MODE == wrong-image ]]; then
        printf 'sha256:%064d\n' 0
      else
        printf '%s\n' "$IMAGE_ID"
      fi
    elif [[ $5 == "$TEST_LATEST" ]]; then
      cat "$TEST_ROOT/latest"
    else
      exit 1
    fi
    ;;
  'image tag')
    source=$3
    if [[ $source == "$TEST_ROLLBACK" ]]; then
      source=$(cat "$TEST_ROOT/rollback")
    fi
    [[ $source =~ ^sha256:[0-9a-f]{64}$ ]]
    case $4 in
      "$TEST_LATEST") printf '%s\n' "$source" > "$TEST_ROOT/latest" ;;
      "$TEST_ROLLBACK") printf '%s\n' "$source" > "$TEST_ROOT/rollback" ;;
      *) exit 1 ;;
    esac
    ;;
  'image rm')
    [[ $3 == "$TEST_LATEST" && -f $TEST_ROOT/load ]]
    rm -- "$TEST_ROOT/latest"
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
  'compose --project-name')
    [[ $3 == clara-cloud && $4 == --env-file && $5 == /dev/null && $6 == --file && $7 == compose.yaml ]]
    shift 7
    case "$1 ${2:-}" in
      'config --services')
        if [[ $TEST_MODE == wrong-service ]]; then
          printf 'clara\n'
        else
          printf 'clara-cloud\n'
        fi
        ;;
      'config --images')
        if [[ $TEST_MODE == wrong-compose ]]; then
          printf '%s\n' "$CONTAINER_IMAGE:other"
        else
          printf '%s\n' "$TEST_LATEST"
        fi
        ;;
      'up --detach')
        [[ "$*" == 'up --detach --no-build --no-deps --pull never --wait --wait-timeout 60 clara-cloud' ]]
        cat "$TEST_ROOT/latest" >> "$TEST_ROOT/up"
        cp "$TEST_ROOT/latest" "$TEST_ROOT/running"
        ;;
      'ps --all')
        [[ "$*" == 'ps --all --quiet clara-cloud' ]]
        if [[ -e $TEST_ROOT/running ]]; then
          printf 'container\n'
        fi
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
    [[ $4 == --format && $6 == container ]]
    if [[ $5 == '{{.Image}}' ]]; then
      printf '%s\n' "$running"
      exit 0
    fi
    [[ $5 == '{{.Image}} {{.State.Health.Status}}' ]]
    health=healthy
    if [[ $running == "$IMAGE_ID" && $TEST_MODE == unhealthy ]]; then
      health=unhealthy
    fi
    printf '%s %s\n' "$running" "$health"
    ;;
  *) exit 1 ;;
esac
STUB

cat > "$bin/ssh" <<'STUB'
#!/usr/bin/env bash
set -euo pipefail
touch "$TEST_ROOT/ssh-called"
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
  local previous_latest=$3
  local expected_status=$4
  local status=0
  local file

  rm -f -- "$DEPLOY_PATH/.deploy.lock"
  for file in load running latest rollback up removed agent-stopped; do
    if [[ -e $test_root/$file ]]; then
      rm -- "$test_root/$file"
    fi
  done
  if [[ -n $previous ]]; then
    printf '%s\n' "$previous" > "$test_root/running"
  fi
  if [[ -n $previous_latest ]]; then
    printf '%s\n' "$previous_latest" > "$test_root/latest"
  fi
  bash "$scripts/deploy.sh" > "$test_root/output" 2>&1 || status=$?
  [[ $status == "$expected_status" ]] || fail "unexpected status for $TEST_MODE"
  [[ -e $test_root/agent-stopped ]] || fail 'ssh-agent was not stopped'
  cmp -s "$DEPLOY_PATH/compose.yaml" <(printf '%s\n' "$base_compose") || fail 'deployment changed the base Compose file'
  cmp -s "$DEPLOY_PATH/.env" <(printf '%s\n' "$base_env") || fail 'deployment changed the environment file'
  [[ ! -e $DEPLOY_PATH/.release.env ]] || fail 'deployment created an image environment file'
  if grep -Fq -e "$DEPLOY_URL" -e "$DEPLOY_HOST" -e "$DEPLOY_SSH_PRIVATE_KEY" "$test_root/output"; then
    fail 'deployment details appeared in the log'
  fi
}

assert_active_image() {
  [[ $(cat "$test_root/running") == "$1" && $(cat "$test_root/latest") == "$1" ]] ||
    fail 'running container and local latest do not match the expected image'
}

run_case success '' '' 0
assert_active_image "$IMAGE_ID"

encoded_path=${DEPLOY_PATH//%/%25}
encoded_path=${encoded_path// /%20}
encoded_path=${encoded_path//\'/%27}
DEPLOY_EXPECTED_PATH="$DEPLOY_PATH" DEPLOY_TARGETS="ssh://$DEPLOY_USER@$DEPLOY_HOST:$DEPLOY_PORT$encoded_path" \
  run_case success "$IMAGE_ID" "$IMAGE_ID" 0
assert_active_image "$IMAGE_ID"

DEPLOY_PORT=22 DEPLOY_TARGETS="ssh://$DEPLOY_USER@$DEPLOY_HOST$encoded_path" run_case success "$IMAGE_ID" "$IMAGE_ID" 0
assert_active_image "$IMAGE_ID"

if DEPLOY_TARGETS="ssh://$DEPLOY_USER@$DEPLOY_HOST/invalid%00" bash "$scripts/deploy.sh" > "$test_root/output" 2>&1; then
  fail 'deployment accepted an invalid target path'
fi
grep -Fq 'Invalid URL encoding in DEPLOY_TARGETS' "$test_root/output" || fail 'the target path was not rejected during parsing'

rm -f -- "$test_root/docker-called" "$test_root/ssh-called"
if DEPLOY_EXPECTED_PATH="$DEPLOY_PATH" DEPLOY_TARGETS="ssh://$DEPLOY_USER@$DEPLOY_HOST:$DEPLOY_PORT/disk/runtime/clara" \
  bash "$scripts/deploy.sh" > "$test_root/output" 2>&1; then
  fail 'deployment accepted the old target path'
fi
grep -Fq 'Deployment directory does not match DEPLOY_EXPECTED_PATH' "$test_root/output" || fail 'the old path was not rejected'
[[ ! -e $test_root/docker-called && ! -e $test_root/ssh-called ]] || fail 'deployment reached Docker or SSH before checking the path'

run_case wrong-image "$TEST_PREVIOUS" "$TEST_PRIOR_LATEST" 1
[[ ! -e $test_root/up ]] || fail 'an unverified image was applied'
[[ $(cat "$test_root/latest") == "$TEST_PRIOR_LATEST" ]] || fail 'latest changed before image verification'

run_case wrong-compose "$TEST_PREVIOUS" "$TEST_PRIOR_LATEST" 1
[[ ! -e $DEPLOY_PATH/.deploy.lock ]] || fail 'deployment locked the directory before validating the Compose image'
[[ ! -e $test_root/up && ! -e $test_root/rollback ]] || fail 'the wrong Compose image was applied'
[[ $(cat "$test_root/latest") == "$TEST_PRIOR_LATEST" ]] || fail 'latest changed before Compose validation'

run_case wrong-service "$TEST_PREVIOUS" "$TEST_PRIOR_LATEST" 1
grep -Fq 'Expected a single Clara Cloud service' "$test_root/output" || fail 'the old Compose service was not rejected'
[[ ! -e $DEPLOY_PATH/.deploy.lock ]] || fail 'deployment locked the directory before validating the Compose service'
[[ ! -e $test_root/up && ! -e $test_root/rollback ]] || fail 'the invalid Compose service was applied'
[[ $(cat "$test_root/latest") == "$TEST_PRIOR_LATEST" ]] || fail 'latest changed before Compose service validation'

run_case no-route '' '' 1
[[ -e $test_root/removed && -d $DEPLOY_PATH/data ]] || fail 'first deployment cleanup did not preserve data'
[[ ! -e $test_root/latest ]] || fail 'the new local latest tag was not removed'

run_case no-route '' "$TEST_PRIOR_LATEST" 1
[[ -e $test_root/removed && -d $DEPLOY_PATH/data ]] || fail 'first deployment cleanup did not preserve data'
[[ $(cat "$test_root/latest") == "$TEST_PRIOR_LATEST" ]] || fail 'the previous local latest tag was not restored'

run_case no-route "$TEST_PREVIOUS" "$TEST_PRIOR_LATEST" 1
assert_active_image "$TEST_PREVIOUS"
[[ $(cat "$test_root/rollback") == "$TEST_PREVIOUS" ]] || fail 'the actual container image was not pinned for rollback'

run_case unhealthy "$TEST_PREVIOUS" "$TEST_PREVIOUS" 1
assert_active_image "$TEST_PREVIOUS"

printf 'Deployment scenarios passed\n'
