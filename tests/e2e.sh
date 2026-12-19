#!/usr/bin/env bash
# shellcheck shell=bash
# - - - - - - - - - - - - - - - - - - - - - - - -
##@Version           :  202612150807-git
# @@Author           :  Jason Hempstead
# @@Contact          :  git-admin@casjaysdev.pro
# @@License          :  MIT
# @@ReadME           :  {scriptname --help | README.md}
# @@Copyright        :  Copyright: (c) 2026 Jason Hempstead, Casjays Developments
# @@Created          :  Tuesday, November 24, 2026 12:00 EST
# @@File             :  e2e.sh
# @@Description      :  AI.md PART 29 chromedp E2E suite for SSR, no-JS, and full-browser flows
# @@Changelog        :  Replace the Playwright layout pass with a hermetic chromedp test suite
# @@TODO             :  none
# @@Other            :  none
# @@Resource         :  none
# @@Terminal App     :  yes
# @@sudo/root        :  no
# @@Template         :  shell/bash
# - - - - - - - - - - - - - - - - - - - - - - - -
# shellcheck disable=SC1001,SC1003,SC2001,SC2003,SC2016,SC2031,SC2090,SC2115,SC2120,SC2155,SC2199,SC2229,SC2317,SC2329
# - - - - - - - - - - - - - - - - - - - - - - - -
VERSION="202612150807-git"
: "$VERSION"
set -eo pipefail

if ! command -v docker >/dev/null 2>&1; then
  echo "ERROR: docker not found. Install Docker to run the browser E2E suite." >&2
  exit 69
fi

PROJECTNAME="${PWD##*/}"
PROJECTORG="${PWD%/*}"
PROJECTORG="${PROJECTORG##*/}"
INTERNAL_NAME="${INTERNAL_NAME:-$PROJECTNAME}"
WTHR_E2E_TIMEOUT="${WTHR_E2E_TIMEOUT:-3600}"
WTHR_E2E_TEST_FILTER="${WTHR_E2E_TEST_FILTER:-.}"
WTHR_E2E_LAYOUT_PATH="${WTHR_E2E_LAYOUT_PATH:-}"
WTHR_E2E_LAYOUT_WIDTH="${WTHR_E2E_LAYOUT_WIDTH:-}"
WTHR_E2E_ADMIN_PATHS="${WTHR_E2E_ADMIN_PATHS:-}"
__new_suffix() { od -An -N4 -tx1 /dev/urandom | tr -d ' \n'; }

PROJECT_TMP_DIR="${PROJECT_TMP_DIR:-${TMPDIR:-$HOME/.local/tmp}/${PROJECTORG}/${INTERNAL_NAME}}"
GO_CACHE="${GO_CACHE:-$PROJECT_TMP_DIR/go/mod}"
GO_BUILD="${GO_BUILD:-$PROJECT_TMP_DIR/go/build}"
mkdir -p "$PROJECT_TMP_DIR/runs" "$GO_CACHE" "$GO_BUILD"
BUILD_DIR=$(mktemp -d "$PROJECT_TMP_DIR/runs/${INTERNAL_NAME}-XXXXXX")
BUILD_DIR=$(cd -- "$BUILD_DIR" && pwd)
# Let the dropped service traverse the run tree without listing it; payload directories remain private.
chmod 0711 "$BUILD_DIR"
CONTAINER_PROJECT_TMP=/e2e/runtime
mkdir -p "$BUILD_DIR/artifacts"
# The server drops privileges after launch and must be able to traverse this
# directory to inspect its own executable during the update check.
chmod 0711 "$BUILD_DIR/artifacts"
mkdir -p "$BUILD_DIR/runtime"/{config,data,db,cache,log,backup,runs}
chmod 0711 "$BUILD_DIR/runtime" "$BUILD_DIR/runtime/runs"
chmod 0700 "$BUILD_DIR/runtime"/{config,data,db,cache,log,backup}

NETWORK_NAME="${PROJECTNAME}-$(__new_suffix)"
BROWSER_CONTAINER="${PROJECTNAME}-$(__new_suffix)"
TEST_CONTAINER="${PROJECTNAME}-$(__new_suffix)"

__cleanup() {
  local status=$?
  if [ "$status" -ne 0 ]; then
    timeout -k 5 30 docker logs "$BROWSER_CONTAINER" >&2 2>/dev/null || true
  fi
  timeout -k 5 60 docker rm -f -v "$BROWSER_CONTAINER" >/dev/null 2>&1 || true
  timeout -k 5 60 docker rm -f -v "$TEST_CONTAINER" >/dev/null 2>&1 || true
  timeout -k 5 60 docker network rm "$NETWORK_NAME" >/dev/null 2>&1 || true
  if [ "$status" -eq 0 ]; then
    rm -r -- "$BUILD_DIR"
  else
    printf 'E2E failure artifacts retained at %s\n' "$BUILD_DIR" >&2
  fi
}
trap __cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

echo "=== Creating isolated Docker network ==="
timeout -k 5 60 docker network create --internal --driver bridge "$NETWORK_NAME" >/dev/null
NETWORK_SUBNET=$(timeout -k 5 30 docker network inspect --format '{{(index .IPAM.Config 0).Subnet}}' "$NETWORK_NAME")
NETWORK_PREFIX=${NETWORK_SUBNET%.*}
BROWSER_IP="${NETWORK_PREFIX}.2"
TEST_IP="${NETWORK_PREFIX}.3"

echo "=== Starting headless Chromium sidecar ==="
timeout -k 30 "$WTHR_E2E_TIMEOUT" docker run --detach --rm --no-healthcheck \
  --name "$BROWSER_CONTAINER" \
  --network "$NETWORK_NAME" \
  --ip="$BROWSER_IP" \
  --memory=2g --cpus=2 --cpu-shares=512 --shm-size=1g \
  --entrypoint /bin/bash \
  chromedp/headless-shell:146.0.7680.165 \
  -c 'socat TCP4-LISTEN:9222,fork TCP4:127.0.0.1:9223 & \
    exec /headless-shell/headless-shell \
    --no-sandbox --use-gl=angle --use-angle=swiftshader \
    --remote-debugging-address=0.0.0.0 --remote-debugging-port=9223 \
    --host-resolver-rules="$1"' \
  _ "MAP localhost $TEST_IP"
BROWSER_IP=$(timeout -k 5 30 docker inspect --format '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$BROWSER_CONTAINER")
if [ -z "$BROWSER_IP" ]; then
  echo "ERROR: could not determine the headless Chromium container address." >&2
  exit 1
fi

echo "=== Building the server and running all three E2E tiers in Docker ==="
timeout -k 30 "$WTHR_E2E_TIMEOUT" docker run --rm --no-healthcheck \
  --name "$TEST_CONTAINER" \
  --network "$NETWORK_NAME" \
  --ip="$TEST_IP" \
  --memory=4g --cpus=2 --cpu-shares=512 \
  -v "$PWD:/app:ro" \
  -v "$BUILD_DIR:/e2e" \
  -v "$GO_CACHE:/usr/local/share/go/pkg/mod" \
  -v "$GO_BUILD:/usr/local/share/go/cache" \
  -w /app \
  -e CGO_ENABLED=0 \
  -e GOFLAGS=-buildvcs=false \
  -e GOMODCACHE=/usr/local/share/go/pkg/mod \
  -e GOCACHE=/usr/local/share/go/cache \
  -e "PROJECT_ORG=$PROJECTORG" \
  -e "INTERNAL_NAME=$INTERNAL_NAME" \
  -e "PROJECT_TMP_DIR=$CONTAINER_PROJECT_TMP" \
  -e "TMPDIR=$CONTAINER_PROJECT_TMP" \
  -e "CONFIG_DIR=$CONTAINER_PROJECT_TMP/config" \
  -e "DATA_DIR=$CONTAINER_PROJECT_TMP/data" \
  -e "DATABASE_DIR=$CONTAINER_PROJECT_TMP/db" \
  -e "CACHE_DIR=$CONTAINER_PROJECT_TMP/cache" \
  -e "LOG_DIR=$CONTAINER_PROJECT_TMP/log" \
  -e "BACKUP_DIR=$CONTAINER_PROJECT_TMP/backup" \
  -e "WTHR_E2E_SERVER_BINARY=/e2e/artifacts/$PROJECTNAME" \
  -e "WTHR_E2E_SERVER_PORT=64127" \
  -e "WTHR_E2E_BASE_URL=http://localhost:64127" \
  -e "WTHR_E2E_CHROME_WS_URL=ws://$BROWSER_IP:9222" \
  -e "WTHR_E2E_TEST_FILTER=$WTHR_E2E_TEST_FILTER" \
  -e "WTHR_E2E_LAYOUT_PATH=$WTHR_E2E_LAYOUT_PATH" \
  -e "WTHR_E2E_LAYOUT_WIDTH=$WTHR_E2E_LAYOUT_WIDTH" \
  -e "WTHR_E2E_ADMIN_PATHS=$WTHR_E2E_ADMIN_PATHS" \
  casjaysdev/go:latest sh -c "set -e; \
    go build -trimpath -ldflags '-s -w' -o \$WTHR_E2E_SERVER_BINARY ./src; \
    go test -v -tags e2e -count=1 -timeout=50m -run \"$WTHR_E2E_TEST_FILTER\" ./tests/e2e/..."

echo "E2E suite completed successfully"
