#!/usr/bin/env bash
# shellcheck shell=bash
# - - - - - - - - - - - - - - - - - - - - - - - -
##@Version           :  202612131335-git
# @@Author           :  Jason Hempstead
# @@Contact          :  git-admin@casjaysdev.pro
# @@License          :  MIT
# @@ReadME           :  {scriptname --help | README.md}
# @@Copyright        :  Copyright: (c) 2026 Jason Hempstead, Casjays Developments
# @@Created          :  Thursday, August 13, 2026 19:24 EDT
# @@File             :  incus.sh
# @@Description      :  AI.md PART 29 full integration testing in Incus system containers, once per init system
# @@Changelog        :  Show matrix server logs on failure; let the last I2P test drop-in override the default
# @@TODO             :  none
# @@Other            :  none
# @@Resource         :  none
# @@Terminal App     :  yes
# @@sudo/root        :  no
# @@Template         :  shell/bash
# - - - - - - - - - - - - - - - - - - - - - - - -
# shellcheck disable=SC1001,SC1003,SC2001,SC2003,SC2016,SC2031,SC2090,SC2115,SC2120,SC2155,SC2199,SC2229,SC2317,SC2329
# - - - - - - - - - - - - - - - - - - - - - - - -
# AI.md PART 29: Full integration testing in Incus system containers, once per init system
BUILD_VERSION_OVERRIDE="${VERSION:-}"
VERSION="202612131335-git"
set -eo pipefail

if ! command -v incus >/dev/null 2>&1; then
  echo "ERROR: incus not found. Install incus or use tests/docker.sh" >&2
  exit 69
fi

# Usage: tests/incus.sh [systemd|openrc|all]   (default: all)
# systemd runs in a Debian container, openrc in an Alpine container; each gets the full test run
MODE="${1:-all}"
case "$MODE" in
  systemd | openrc) MODES="$MODE" ;;
  all) MODES="systemd openrc" ;;
  *)
    echo "Usage: $0 [systemd|openrc|all]"
    exit 2
    ;;
esac

PROJECT_NAME=$(basename "$PWD")
PROJECT_ORG=$(basename "$(dirname "$PWD")")
INTERNAL_NAME="${INTERNAL_NAME:-$PROJECT_NAME}"
INTERNAL_ORG="${INTERNAL_ORG:-$PROJECT_ORG}"
CONTAINER_SUFFIX=$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')
CONTAINER_PREFIX="${PROJECT_NAME}-${CONTAINER_SUFFIX}"
NETWORK_NAME="${PROJECT_NAME}-t-${CONTAINER_SUFFIX}"
NETWORK_CREATED=0
CONTAINERS=()
SCRIPT_DIR=$(cd -- "$(dirname -- "$0")" && pwd)

# Incus images, one per init system: systemd uses the latest Debian stable, OpenRC uses the
# newest numbered Alpine release (update the pinned Alpine version when a new stable branch ships).
INCUS_IMAGE_SYSTEMD="images:debian/trixie"
ALPINE_STABLE="${ALPINE_STABLE:-3.25}"
INCUS_IMAGE_OPENRC="images:alpine/${ALPINE_STABLE}"

INCUS_CPUS="${INCUS_CPUS:-2}"
INCUS_MEM="${INCUS_MEM:-4GiB}"
INCUS_CPU_PRIORITY="${INCUS_CPU_PRIORITY:-2}"
INCUS_OP_TIMEOUT="${INCUS_OP_TIMEOUT:-60}"
INCUS_INSTALL_TIMEOUT="${INCUS_INSTALL_TIMEOUT:-900}"
INCUS_RUN_TIMEOUT="${INCUS_RUN_TIMEOUT:-3600}"
DOCKER_TIMEOUT="${DOCKER_TIMEOUT:-3600}"

TMP_ROOT="${TMPDIR:-$HOME/.local/tmp}"
WTHR_PROJECT_TMP_DIR="${PROJECT_TMP_DIR:-$TMP_ROOT/$PROJECT_ORG/$INTERNAL_NAME}"
WTHR_GO_CACHE="${GO_CACHE:-$WTHR_PROJECT_TMP_DIR/go/mod}"
WTHR_GO_BUILD="${GO_BUILD:-$WTHR_PROJECT_TMP_DIR/go/build}"
WTHR_BIN_DIR="${BINDIR:-$WTHR_PROJECT_TMP_DIR/go/bin}"
BUILD_CONTAINER="${PROJECT_NAME}-${CONTAINER_SUFFIX}"

__cleanup() {
  local status="${1:-$?}" c
  trap - EXIT INT TERM
  for c in "${CONTAINERS[@]}"; do
    if ! timeout -k 5 "$INCUS_OP_TIMEOUT" incus delete --force "$c"; then
      printf 'Failed to delete Incus test container %s.\n' "$c" >&2
      status=1
    fi
  done
  if [ "$NETWORK_CREATED" -eq 1 ] && ! timeout -k 5 "$INCUS_OP_TIMEOUT" incus network delete "$NETWORK_NAME"; then
    printf 'Failed to delete Incus test network %s.\n' "$NETWORK_NAME" >&2
    status=1
  fi
  exit "$status"
}
trap '__cleanup $?' EXIT
trap '__cleanup 130' INT
trap '__cleanup 143' TERM

mkdir -p "$WTHR_PROJECT_TMP_DIR/go/bin" "$WTHR_PROJECT_TMP_DIR/go/mod" "$WTHR_PROJECT_TMP_DIR/go/build" "$WTHR_GO_CACHE" "$WTHR_GO_BUILD" "$WTHR_BIN_DIR"
echo "=== Creating isolated Incus network ${NETWORK_NAME} ==="
timeout -k 30 "$INCUS_INSTALL_TIMEOUT" incus network create "$NETWORK_NAME"
NETWORK_CREATED=1
BINARY_VERSION="${BUILD_VERSION_OVERRIDE:-$(git rev-parse --short=7 HEAD 2>/dev/null || printf 'devel')}"
WTHR_COMMIT_ID="${COMMIT_ID:-$(git rev-parse --short=7 HEAD 2>/dev/null || printf 'N/A')}"
WTHR_BUILD_EPOCH="${BUILD_EPOCH:-$(date -u +%s)}"
if [ -z "${OFFICIAL_SITE:-}" ] && [ -f site.txt ]; then
  OFFICIAL_SITE=$(<site.txt)
fi
WTHR_OFFICIAL_SITE="${OFFICIAL_SITE:-}"
BUILD_LDFLAGS="-X 'main.Version=${BINARY_VERSION}' -X 'main.CommitID=${WTHR_COMMIT_ID}' -X 'main.BuildEpoch=${WTHR_BUILD_EPOCH}' -X 'main.OfficialSite=${WTHR_OFFICIAL_SITE}'"

echo "=== Building host-platform debug binaries in Docker ==="
timeout -k 30 "$DOCKER_TIMEOUT" docker run --rm --no-healthcheck \
  --memory=4g --cpus=2 --cpu-shares=512 --name "$BUILD_CONTAINER" \
  -v "$PWD:/app" -v "$WTHR_BIN_DIR:/project-tmp/go/bin" \
  -v "$WTHR_GO_CACHE:/usr/local/share/go/pkg/mod" \
  -v "$WTHR_GO_BUILD:/usr/local/share/go/cache" \
  -w /app \
  -e CGO_ENABLED=0 -e GOFLAGS=-buildvcs=false \
  -e GOMODCACHE=/usr/local/share/go/pkg/mod -e GOCACHE=/usr/local/share/go/cache \
  -e "PROJECT_NAME=$PROJECT_NAME" -e "BUILD_LDFLAGS=$BUILD_LDFLAGS" \
  -e BUILD_GCFLAGS='all=-N -l' \
  casjaysdev/go:latest sh -c '
    set -e
    go mod download
    go build -buildvcs=false -gcflags "$BUILD_GCFLAGS" -ldflags "$BUILD_LDFLAGS" -o "/project-tmp/go/bin/$PROJECT_NAME" ./src
    if [ -d src/client ]; then
      go build -buildvcs=false -gcflags "$BUILD_GCFLAGS" -ldflags "$BUILD_LDFLAGS" -o "/project-tmp/go/bin/$PROJECT_NAME-cli" ./src/client
    fi
    if [ -d src/agent ]; then
      go build -buildvcs=false -gcflags "$BUILD_GCFLAGS" -ldflags "$BUILD_LDFLAGS" -o "/project-tmp/go/bin/$PROJECT_NAME-agent" ./src/agent
    fi
  '

__iexec() {
  local container="$1"
  shift
  timeout -k 5 "$INCUS_OP_TIMEOUT" incus exec "$container" -- "$@"
}

__iexec_install() {
  local container="$1"
  shift
  timeout -k 30 "$INCUS_INSTALL_TIMEOUT" incus exec "$container" -- "$@"
}

__iexec_run() {
  local container="$1"
  shift
  timeout -k 30 "$INCUS_RUN_TIMEOUT" incus exec "$container" -- "$@"
}

__ipush() {
  timeout -k 5 "$INCUS_OP_TIMEOUT" incus file push "$@"
}

REMOTE_LIB=$(
  cat <<'REMOTE_LIB_EOF'
INTERNAL_NAME="${INTERNAL_NAME:-$PROJECT_NAME}"
INTERNAL_ORG="${INTERNAL_ORG:-$PROJECT_ORG}"
FAILURES=0
__fail() { echo "✗ FAILED: $*" >&2; FAILURES=$((FAILURES + 1)); }
__pass() { echo "✓ $*"; }
__check() { local d="$1"; shift; if "$@" >/dev/null 2>&1; then __pass "$d"; else __fail "$d"; fi; }
__check_not() { local d="$1"; shift; if "$@" >/dev/null 2>&1; then __fail "$d"; else __pass "$d"; fi; }
__wait_for() { local n="$1" i; shift; for i in $(seq 1 "$n"); do "$@" >/dev/null 2>&1 && return 0; sleep 1; done; return 1; }

# The service listens on the port it saved in server.yml (random 64xxx on first run), never a fixed one
__svc_port() {
    awk '
        /^server:[[:space:]]*($|#)/ { in_server = 1; next }
        /^[^[:space:]#][^:]*:/ { if (in_server) exit; next }
        in_server && $1 == "port:" { gsub(/"/, "", $2); print $2; exit }
    ' "/etc/${INTERNAL_ORG}/${INTERNAL_NAME}/server.yml"
}
__api_url() { echo "http://localhost:$(__svc_port)/api/v1/server/healthz"; }
__healthz() { curl -q -LSs --max-time 10 -H 'Accept: application/json' "$(__api_url)"; }
__healthz_up() { __healthz | jq -e '.status' >/dev/null; }
__json_health_at() { curl -q -LSs --max-time 10 -H 'Accept: application/json' "$1" | jq -e '.status' >/dev/null; }
__text_health_at() { curl -q -LSs --max-time 10 -H 'Accept: text/plain' "$1" | grep -Eq '^(status|Status):'; }
__overlay() { __healthz | jq -r ".features.$1.$2"; }

# One set of service helpers per init system; the test steps are identical for both
if [ "$INIT_MODE" = "systemd" ]; then
    UNIT_FILE="/etc/systemd/system/${INTERNAL_NAME}.service"
    __svc_active()  { systemctl is-active --quiet "$INTERNAL_NAME"; }
    __svc_enabled() { systemctl is-enabled --quiet "$INTERNAL_NAME"; }
    __svc_pid()     { systemctl show -p MainPID --value "$INTERNAL_NAME"; }
else
    UNIT_FILE="/etc/init.d/${INTERNAL_NAME}"
    __svc_active()  { rc-service "$INTERNAL_NAME" status 2>&1 | grep -q -- started; }
    __svc_enabled() { rc-update show default | grep -qw -- "$INTERNAL_NAME"; }
    __svc_pid()     { cat "/var/run/${INTERNAL_ORG}/${INTERNAL_NAME}/${INTERNAL_NAME}.pid"; }
fi
__svc_stopped() { ! __svc_active; }
REMOTE_LIB_EOF
)

REMOTE_MAIN=$(
  cat <<'REMOTE_MAIN_EOF'
echo "=== [$INIT_MODE] Init system identity ==="
if [ "$INIT_MODE" = "systemd" ]; then
    __check "PID 1 is systemd" test "$(< /proc/1/comm)" = "systemd"
else
    __check "OpenRC is running" test -d /run/openrc
    __check "no systemd in this container" test ! -d /run/systemd/system
fi

echo "=== Version Check ==="
${PROJECT_NAME} --version
ACTUAL_VERSION=$(${PROJECT_NAME} --version | awk 'NR == 1 {print $2}')
__check "binary version follows the build version source" test "$ACTUAL_VERSION" = "$BINARY_VERSION"

echo "=== Help Check ==="
${PROJECT_NAME} --help

echo "=== Binary Info ==="
ls -lh /usr/local/bin/${PROJECT_NAME}
file /usr/local/bin/${PROJECT_NAME}

echo "=== [$INIT_MODE] Service install (--service --install also enables and starts) ==="
${PROJECT_NAME} --service --install
__check "service file installed at ${UNIT_FILE}" test -f "$UNIT_FILE"
if [ "$INIT_MODE" = "openrc" ]; then
    __check "init script starts with #!/sbin/openrc-run" sh -c "head -1 '$UNIT_FILE' | grep -q -- '^#!/sbin/openrc-run'"
    __check "init script is executable" test -x "$UNIT_FILE"
    __check_not "init script is not a SysV script" grep -q -- 'BEGIN INIT INFO' "$UNIT_FILE"
fi
__check "service enabled at boot" __svc_enabled
__check "service active after install" __wait_for 30 __svc_active
__check "health endpoint answers after install" __wait_for 180 __healthz_up

echo "=== [$INIT_MODE] Service restart ==="
OLD_PID=$(__svc_pid)
${PROJECT_NAME} --service restart
__check "service active after restart" __wait_for 30 __svc_active
__check "health endpoint answers after restart" __wait_for 180 __healthz_up
__check "restart replaced the process" test "$(__svc_pid)" != "$OLD_PID"

echo "=== [$INIT_MODE] Service stop and start ==="
${PROJECT_NAME} --service stop
__check "service stopped" __wait_for 30 __svc_stopped
__check_not "health endpoint is down while stopped" curl -q -LSsf --max-time 3 "$(__api_url)"
${PROJECT_NAME} --service start
__check "service active after start" __wait_for 30 __svc_active
__check "health endpoint answers after start" __wait_for 180 __healthz_up

echo "=== API Endpoint Tests ==="
__check "/api/v1/server/healthz returns a health payload" __json_health_at "$(__api_url)"
__check "/api/v1/server/healthz.txt returns text health" __text_health_at "$(__api_url).txt"
__check "Accept JSON returns a health payload" __json_health_at "http://localhost:$(__svc_port)/server/healthz"
__check "Accept text/plain returns text health" __text_health_at "http://localhost:$(__svc_port)/server/healthz"

echo "=== Binary Rename Tests ==="
WTHR_PROJECT_TMP_DIR="${WTHR_PROJECT_TMP_DIR:-${TMPDIR:-$HOME/.local/tmp}/$PROJECT_ORG/$INTERNAL_NAME}"
mkdir -p "$WTHR_PROJECT_TMP_DIR/runs"
RENAMED_BIN_DIR=$(mktemp -d "$WTHR_PROJECT_TMP_DIR/runs/${INTERNAL_NAME}-XXXXXX")
trap 'rm -r -- "$RENAMED_BIN_DIR"' EXIT
cp "/usr/local/bin/${PROJECT_NAME}" "$RENAMED_BIN_DIR/renamed-server"
chmod +x "$RENAMED_BIN_DIR/renamed-server"
if "$RENAMED_BIN_DIR/renamed-server" --help 2>&1 | grep -q -- 'renamed-server'; then
  __pass "Server binary rename works (--help shows actual name)"
else
  __fail "Server --help does not show renamed binary name"
fi

echo "=== Client Tests ==="
if [ -f /usr/local/bin/${PROJECT_NAME}-cli ]; then
    ${PROJECT_NAME}-cli --version || __fail "CLI --version"
    ${PROJECT_NAME}-cli --help || __fail "CLI --help"
    cp "/usr/local/bin/${PROJECT_NAME}-cli" "$RENAMED_BIN_DIR/renamed-cli"
    chmod +x "$RENAMED_BIN_DIR/renamed-cli"
    if "$RENAMED_BIN_DIR/renamed-cli" --help 2>&1 | grep -q -- 'renamed-cli'; then
        __pass "CLI binary rename works"
    else
        __fail "CLI --help does not show renamed binary name"
    fi
else
    echo 'client not installed - skipping'
fi

echo "=== [$INIT_MODE] Tor hidden service (tor is installed in this container) ==="
DATA_ROOT="/var/lib/${INTERNAL_ORG}/${INTERNAL_NAME}"
CONF_ROOT="/etc/${INTERNAL_ORG}/${INTERNAL_NAME}"
mkdir -p "${CONF_ROOT}/server.d"
printf 'tor:\n  expose: true\n' > "${CONF_ROOT}/server.d/zz-incus-tor-expose.yml"
chmod 0644 "${CONF_ROOT}/server.d/zz-incus-tor-expose.yml"
${PROJECT_NAME} --service restart
__check "health endpoint answers after enabling Tor address exposure" __wait_for 180 __healthz_up
__check "tor binary is installed" command -v tor
__check "features.tor.enabled is true" test "$(__overlay tor enabled)" = "true"
case "$(__overlay tor status)" in
    disabled|starting|healthy|unavailable) __pass "features.tor.status is one of the four contract words" ;;
    *) __fail "features.tor.status is not one of the four contract words" ;;
esac
# Bootstrap needs outbound network. REQUIRE_OVERLAY=1 makes a missing network a failure instead of a SKIP.
for _ in $(seq 1 "${TOR_WAIT:-300}"); do [ "$(__overlay tor status)" = "healthy" ] && break; sleep 1; done
if [ "$(__overlay tor status)" = "healthy" ]; then
    if [[ "$(__overlay tor hostname)" =~ ^[a-z2-7]{56}\.onion$ ]]; then __pass "tor hostname is a v3 onion address"; else __fail "tor hostname is not a v3 onion address: $(__overlay tor hostname)"; fi
    __check "features.tor.running is true" test "$(__overlay tor running)" = "true"
    __check "checks.tor is ok" test "$(__healthz | jq -r '.checks.tor')" = "ok"
    __check "onion hostname file persisted" test -s "${DATA_ROOT}/tor/site/hostname"
    for d in "${CONF_ROOT}/tor" "${DATA_ROOT}/tor" "${DATA_ROOT}/tor/site"; do
        __check "$d is mode 700" test "$(stat -c %a "$d")" = "700"
    done
elif [ "${REQUIRE_OVERLAY:-0}" = "1" ]; then
    __fail "Tor did not become healthy within ${TOR_WAIT:-300}s"
else
      echo "SKIP: Tor did not bootstrap within ${TOR_WAIT:-300}s (no outbound network?). The contract is still checked." >&2
    case "$(__overlay tor status)" in
        starting) __check "starting maps to checks.tor ok" test "$(__healthz | jq -r '.checks.tor')" = "ok" ;;
        unavailable) __check "unavailable maps to checks.tor degraded" test "$(__healthz | jq -r '.checks.tor')" = "degraded" ;;
        *) __fail "Tor is neither starting nor unavailable while not healthy" ;;
    esac
fi
if __healthz | grep -Eq -- '/(etc|var|home|config|data)/'; then __fail "health response leaks a filesystem path"; else __pass "health response carries no filesystem path"; fi

echo "=== [$INIT_MODE] Tor missing binary (must be disabled, never an error) ==="
TOR_BIN=$(readlink -f "$(command -v tor)")
mv "$TOR_BIN" "${TOR_BIN}.hidden"
${PROJECT_NAME} --service restart
__wait_for 180 __healthz_up
__check "enabled is false without the binary" test "$(__overlay tor enabled)" = "false"
__check "running is false" test "$(__overlay tor running)" = "false"
__check "status is disabled" test "$(__overlay tor status)" = "disabled"
__check "hostname is empty" test -z "$(__overlay tor hostname)"
__check "checks.tor is omitted" test "$(__healthz | jq '(.checks | has("tor"))')" = "false"
mv "${TOR_BIN}.hidden" "$TOR_BIN"
${PROJECT_NAME} --service restart
__wait_for 180 __healthz_up

echo "=== [$INIT_MODE] I2P (opt-in, i2pd is installed in this container) ==="
__check "i2pd binary is installed" command -v i2pd
__check "i2p is disabled by default" test "$(__overlay i2p status)" = "disabled"
__check "features.i2p.enabled is false by default" test "$(__overlay i2p enabled)" = "false"
__check "checks.i2p is omitted by default" test "$(__healthz | jq '(.checks | has("i2p"))')" = "false"
# Opt in through a server.d drop-in (this also exercises the drop-in directory)
mkdir -p "${CONF_ROOT}/server.d"
printf 'i2p:\n  enabled: true\n  expose: true\n' > "${CONF_ROOT}/server.d/zz-i2p.yml"
chmod 0644 "${CONF_ROOT}/server.d/zz-i2p.yml"
${PROJECT_NAME} --service restart
__wait_for 180 __healthz_up
__check "features.i2p.enabled is true after opt-in" test "$(__overlay i2p enabled)" = "true"
__check "features.i2p.provider is i2pd" test "$(__overlay i2p provider)" = "i2pd"
case "$(__overlay i2p status)" in
    starting|healthy|unavailable) __pass "features.i2p.status is a contract word for an enabled network" ;;
    *) __fail "features.i2p.status is not valid for an enabled network" ;;
esac
for _ in $(seq 1 "${I2P_WAIT:-600}"); do [ "$(__overlay i2p status)" = "healthy" ] && break; sleep 1; done
if [ "$(__overlay i2p status)" = "healthy" ]; then
    if [[ "$(__overlay i2p hostname)" =~ ^[a-z2-7]{52}\.b32\.i2p$ ]]; then __pass "i2p hostname is a .b32.i2p address"; else __fail "i2p hostname is not a .b32.i2p address: $(__overlay i2p hostname)"; fi
    __check "features.i2p.running is true" test "$(__overlay i2p running)" = "true"
    __check "checks.i2p is ok" test "$(__healthz | jq -r '.checks.i2p')" = "ok"
    __check "destination key persisted" sh -c "find '${DATA_ROOT}/i2p/site' -type f -size +0 | grep -q -- ."
elif [ "${REQUIRE_OVERLAY:-0}" = "1" ]; then
    __fail "I2P did not become healthy within ${I2P_WAIT:-600}s"
else
      echo "SKIP: I2P did not build tunnels within ${I2P_WAIT:-600}s (no outbound network?). The contract is still checked." >&2
fi
if __healthz | grep -Eq -- '/(etc|var|home|config|data)/'; then __fail "health response leaks a filesystem path"; else __pass "health response carries no filesystem path"; fi

echo "=== [$INIT_MODE] I2P missing provider (opted in, no i2pd: disabled, never an error) ==="
I2PD_BIN=$(readlink -f "$(command -v i2pd)")
mv "$I2PD_BIN" "${I2PD_BIN}.hidden"
${PROJECT_NAME} --service restart
__wait_for 180 __healthz_up
__check "enabled is false without a provider" test "$(__overlay i2p enabled)" = "false"
__check "status is disabled" test "$(__overlay i2p status)" = "disabled"
__check "provider is none" test "$(__overlay i2p provider)" = "none"
__check "checks.i2p is omitted" test "$(__healthz | jq '(.checks | has("i2p"))')" = "false"
mv "${I2PD_BIN}.hidden" "$I2PD_BIN"
rm -f "${CONF_ROOT}/server.d/zz-i2p.yml"
${PROJECT_NAME} --service restart
__wait_for 180 __healthz_up

[ "$FAILURES" -eq 0 ] || { echo "ERROR: $FAILURES checks failed" >&2; exit 1; }
echo "=== [$INIT_MODE] Main tests passed ==="
REMOTE_MAIN_EOF
)

REMOTE_AFTER=$(
  cat <<'REMOTE_AFTER_EOF'
echo "=== [$INIT_MODE] Boot persistence (container was restarted) ==="
__check "service still enabled after reboot" __svc_enabled
__check "service came back after reboot" __wait_for 120 __svc_active
__check "health endpoint answers after reboot" __wait_for 120 __healthz_up

echo "=== [$INIT_MODE] Service disable (keeps the service file) ==="
${PROJECT_NAME} --service --disable
__check_not "service not enabled after --disable" __svc_enabled
__check "service not active after --disable" __wait_for 30 __svc_stopped
__check "service file kept after --disable" test -f "$UNIT_FILE"

echo "=== [$INIT_MODE] Service re-install ==="
${PROJECT_NAME} --service --install
__check "service enabled again" __svc_enabled
__check "service active again" __wait_for 30 __svc_active
__check "health endpoint answers again" __wait_for 180 __healthz_up

echo "=== [$INIT_MODE] Service uninstall (confirmation prompt answered with y) ==="
printf 'y\n' | ${PROJECT_NAME} --service --uninstall
__check_not "service file removed" test -e "$UNIT_FILE"
__check_not "service not enabled" __svc_enabled
__check "service not active" __wait_for 30 __svc_stopped
__check_not "data directory removed" test -d "/var/lib/${INTERNAL_ORG}/${INTERNAL_NAME}"

[ "$FAILURES" -eq 0 ] || { echo "ERROR: $FAILURES checks failed" >&2; exit 1; }
echo "=== [$INIT_MODE] All tests passed ==="
REMOTE_AFTER_EOF
)

# Run a script inside the container with the init mode and project names
__remote() {
  local container="$1" init="$2" script="$3"
  printf '%s\n' "$script" | timeout -k 30 "$INCUS_RUN_TIMEOUT" incus exec "$container" -- env INIT_MODE="$init" PROJECT_NAME="$PROJECT_NAME" PROJECT_ORG="$PROJECT_ORG" \
    INTERNAL_NAME="$INTERNAL_NAME" INTERNAL_ORG="$INTERNAL_ORG" BINARY_VERSION="$BINARY_VERSION" REQUIRE_OVERLAY="${REQUIRE_OVERLAY:-0}" \
    TOR_WAIT="${TOR_WAIT:-300}" I2P_WAIT="${I2P_WAIT:-600}" bash -s
}

# Wait until the container accepts commands, its init system finished booting and the network is up
__wait_boot() {
  local container="$1" init="$2" state
  for _ in $(seq 1 60); do
    timeout -k 2 10 incus exec "$container" -- true 2>/dev/null && break
    sleep 1
  done
  if [ "$init" = "systemd" ]; then
    # "degraded" is normal in a container; only "starting" means boot is unfinished
    for _ in $(seq 1 90); do
      state=$(timeout -k 2 10 incus exec "$container" -- systemctl is-system-running 2>/dev/null || true)
      [ -n "$state" ] && [ "$state" != "starting" ] && break
      sleep 1
    done
  else
    for _ in $(seq 1 60); do
      timeout -k 2 10 incus exec "$container" -- test -d /run/openrc 2>/dev/null && break
      sleep 1
    done
  fi
  for _ in $(seq 1 60); do
    timeout -k 2 10 incus exec "$container" -- sh -c 'ip route | grep -q -- "^default"' 2>/dev/null && break
    sleep 1
  done
}

__run_mode() {
  local init="$1" image container
  if [ "$init" = "systemd" ]; then image="$INCUS_IMAGE_SYSTEMD"; else image="$INCUS_IMAGE_OPENRC"; fi
  container="${CONTAINER_PREFIX}-${init}"
  if incus info "$container" >/dev/null 2>&1; then
    printf 'ERROR: refusing to replace existing Incus test container %s.\n' "$container" >&2
    return 1
  fi
  CONTAINERS+=("$container")

  echo "=== [$init] Launching Incus container ($image) ==="
  timeout -k 30 "$INCUS_INSTALL_TIMEOUT" incus launch "$image" "$container" --network "$NETWORK_NAME" \
    -c "limits.cpu=$INCUS_CPUS" \
    -c "limits.memory=$INCUS_MEM" \
    -c "limits.cpu.priority=$INCUS_CPU_PRIORITY"
  __wait_boot "$container" "$init"

  echo "=== [$init] Installing test tools, tor and i2pd ==="
  if [ "$init" = "systemd" ]; then
    __iexec_install "$container" bash -c 'apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq curl jq file tor i2pd' >/dev/null
    # The distro tor/i2pd services are NOT what is tested: the server runs its own dedicated, isolated instances
    __iexec "$container" systemctl disable --now tor.service tor@default.service i2pd.service 2>/dev/null || true
  else
    __iexec_install "$container" sh -c 'apk add --no-cache bash curl jq file util-linux tor i2pd' >/dev/null
    __iexec "$container" sh -c 'rc-service tor stop; rc-service i2pd stop; rc-update del tor; rc-update del i2pd' 2>/dev/null || true
  fi

  echo "=== [$init] Copying binaries to container ==="
  __ipush "${WTHR_BIN_DIR}/${PROJECT_NAME}" "$container/usr/local/bin/"
  __iexec "$container" chmod +x "/usr/local/bin/${PROJECT_NAME}"
  if [ -f "${WTHR_BIN_DIR}/${PROJECT_NAME}-cli" ]; then
    __ipush "${WTHR_BIN_DIR}/${PROJECT_NAME}-cli" "$container/usr/local/bin/"
    __iexec "$container" chmod +x "/usr/local/bin/${PROJECT_NAME}-cli"
  fi
  __ipush "${SCRIPT_DIR}/lib/matrix.sh" "$container/usr/local/bin/matrix.sh"
  __iexec "$container" chmod +x /usr/local/bin/matrix.sh

  echo "=== [$init] Running tests in Incus ==="
  __remote "$container" "$init" "${REMOTE_LIB}"$'\n'"${REMOTE_MAIN}"

  echo "=== [$init] Restarting the container (boot persistence) ==="
  timeout -k 30 "$INCUS_OP_TIMEOUT" incus restart "$container"
  __wait_boot "$container" "$init"
  __remote "$container" "$init" "${REMOTE_LIB}"$'\n'"${REMOTE_AFTER}"

  # The shared route/header/auth matrix starts its own server on port 80, so it runs after the
  # service is uninstalled and nothing else holds the port
  echo "=== [$init] Running the route/header matrix ==="
  __iexec "$container" mkdir -p /matrix-logs
  if ! __iexec_run "$container" /usr/local/bin/matrix.sh "$PROJECT_NAME" "$PROJECT_ORG" "$INTERNAL_NAME"; then
    echo "=== [$init] Route/header matrix server logs ===" >&2
    __iexec "$container" sh -c '
      for log_file in /matrix-logs/stdout-server.log /matrix-logs/app-server.log; do
        if [ -f "$log_file" ]; then
          echo "--- $log_file"
          grep -n -C 4 -E -- "template .* failed|panic:" "$log_file" || tail -n 200 "$log_file"
        fi
      done
    ' >&2 || true
    return 1
  fi
}

# One container per init system, run one after the other (never in parallel)
__run_mode_list() {
  local init
  for init in $MODES; do
    __run_mode "$init"
  done
}
__run_mode_list

echo "Incus tests completed successfully ($MODES)"

# ex: ts=2 sw=2 et filetype=sh
