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
# @@File             :  docker.sh
# @@Description      :  AI.md PART 29 container testing in Docker with a route/header matrix
# @@Changelog        :  Run the shared tests/lib/matrix.sh suite so Docker and Incus stay identical
# @@TODO             :  none
# @@Other            :  none
# @@Resource         :  none
# @@Terminal App     :  yes
# @@sudo/root        :  no
# @@Template         :  shell/bash
# - - - - - - - - - - - - - - - - - - - - - - - -
# shellcheck disable=SC1001,SC1003,SC2001,SC2003,SC2016,SC2031,SC2090,SC2115,SC2120,SC2155,SC2199,SC2229,SC2317,SC2329
# - - - - - - - - - - - - - - - - - - - - - - - -
# AI.md PART 29: Docker is the basic binary-validation tier; Incus is standalone
VERSION="202612131335-git"
set -eo pipefail

if ! command -v docker >/dev/null 2>&1; then
  echo "ERROR: docker not found. Install docker or use tests/incus.sh" >&2
  exit 69
fi

PROJECTNAME="${PWD##*/}"
PROJECTORG="${PWD%/*}"
PROJECTORG="${PROJECTORG##*/}"
INTERNAL_NAME="${INTERNAL_NAME:-$PROJECTNAME}"
SCRIPT_DIR=$(cd -- "$(dirname -- "$0")" && pwd)

__new_container_name() {
  local suffix
  suffix=$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')
  printf '%s-%s\n' "$PROJECTNAME" "$suffix"
}

PROJECT_TMP_DIR="${PROJECT_TMP_DIR:-${TMPDIR:-$HOME/.local/tmp}/${PROJECTORG}/${INTERNAL_NAME}}"
mkdir -p "$PROJECT_TMP_DIR/go/bin" "$PROJECT_TMP_DIR/go/mod" "$PROJECT_TMP_DIR/go/build" "$PROJECT_TMP_DIR/runs"
BUILD_DIR=$(mktemp -d "$PROJECT_TMP_DIR/runs/${INTERNAL_NAME}-XXXXXX")
BUILD_DIR=$(cd -- "$BUILD_DIR" && pwd)
chmod 0700 "$BUILD_DIR"
BUILD_CONTAINER=$(__new_container_name)
TEST_CONTAINER=$(__new_container_name)
__cleanup() {
  local status="${1:-$?}"
  trap - EXIT INT TERM
  if [ "$status" -eq 0 ]; then
    if ! rm -r -- "$BUILD_DIR"; then
      printf 'ERROR: failed to remove Docker test artifacts at %s.\n' "$BUILD_DIR" >&2
      status=1
    fi
  else
    printf 'Test artifacts retained at %s\n' "$BUILD_DIR" >&2
  fi
  exit "$status"
}
trap '__cleanup $?' EXIT
trap '__cleanup 130' INT
trap '__cleanup 143' TERM

GO_CACHE="${GO_CACHE:-$PROJECT_TMP_DIR/go/mod}"
GO_BUILD="${GO_BUILD:-$PROJECT_TMP_DIR/go/build}"
BIN_DIR="${BINDIR:-$PROJECT_TMP_DIR/go/bin}"
mkdir -p "$GO_CACHE" "$GO_BUILD" "$BIN_DIR"
BINARY_VERSION="${VERSION:-$(git rev-parse --short=7 HEAD 2>/dev/null || printf 'devel')}"
COMMIT_ID="${COMMIT_ID:-$(git rev-parse --short=7 HEAD 2>/dev/null || printf 'N/A')}"
BUILD_EPOCH="${BUILD_EPOCH:-$(date -u +%s)}"
if [ -z "${OFFICIAL_SITE:-}" ] && [ -f site.txt ]; then
  OFFICIAL_SITE=$(<site.txt)
fi
OFFICIAL_SITE="${OFFICIAL_SITE:-}"
BUILD_LDFLAGS="-X 'main.Version=${BINARY_VERSION}' -X 'main.CommitID=${COMMIT_ID}' -X 'main.BuildEpoch=${BUILD_EPOCH}' -X 'main.OfficialSite=${OFFICIAL_SITE}'"
BUILD_GCFLAGS='all=-N -l'

echo "=== Building host-platform debug binaries in the Go toolchain container ==="
timeout -k 30 "${DOCKER_TIMEOUT:-3600}" docker run --rm --no-healthcheck \
  --memory=4g --cpus=2 --cpu-shares=512 --name "$BUILD_CONTAINER" \
  -v "$PWD:/app" -v "$PROJECT_TMP_DIR:$PROJECT_TMP_DIR" \
  -v "$BIN_DIR:$BIN_DIR" \
  -v "$GO_CACHE:/usr/local/share/go/pkg/mod" \
  -v "$GO_BUILD:/usr/local/share/go/cache" \
  -w /app \
  -e CGO_ENABLED=0 -e GOFLAGS=-buildvcs=false \
  -e GOMODCACHE=/usr/local/share/go/pkg/mod -e GOCACHE=/usr/local/share/go/cache \
  -e "BINDIR=$BIN_DIR" -e "PROJECT_NAME=$PROJECTNAME" \
  -e "BUILD_LDFLAGS=$BUILD_LDFLAGS" -e "BUILD_GCFLAGS=$BUILD_GCFLAGS" \
  casjaysdev/go:latest sh -c '
    set -e
    go mod download
    go build -buildvcs=false -gcflags "$BUILD_GCFLAGS" -ldflags "$BUILD_LDFLAGS" -o "$BINDIR/$PROJECT_NAME" ./src
    if [ -d src/client ]; then
      go build -buildvcs=false -gcflags "$BUILD_GCFLAGS" -ldflags "$BUILD_LDFLAGS" -o "$BINDIR/$PROJECT_NAME-cli" ./src/client
    fi
    if [ -d src/agent ]; then
      go build -buildvcs=false -gcflags "$BUILD_GCFLAGS" -ldflags "$BUILD_LDFLAGS" -o "$BINDIR/$PROJECT_NAME-agent" ./src/agent
    fi
  '

cp "$SCRIPT_DIR/lib/matrix.sh" "$BUILD_DIR/matrix.sh"
chmod +x "$BUILD_DIR/matrix.sh"
mkdir -p "$BUILD_DIR/logs"

echo "=== Running route/header matrix in alpine:latest ==="
timeout -k 30 "${DOCKER_TIMEOUT:-3600}" docker run --rm --no-healthcheck --memory=4g --cpus=2 --cpu-shares=512 \
  --tmpfs /tmp:rw,exec,size=1g \
  --name "$TEST_CONTAINER" \
  -v "$BIN_DIR:/artifacts:ro" \
  -v "$BUILD_DIR:/matrix-run:ro" \
  -v "$BUILD_DIR/logs:/matrix-logs" \
  -e "PROJECTNAME=$PROJECTNAME" \
  -e "PROJECTORG=$PROJECTORG" \
  -e "INTERNAL_NAME=$INTERNAL_NAME" \
  -e TMPDIR=/matrix-logs \
  alpine:latest sh -c '
    set -e
    apk add --no-cache curl bash file jq util-linux tor i2pd tzdata ca-certificates >/dev/null
    cp "/artifacts/$PROJECTNAME" /usr/local/bin/
    cp "/artifacts/${PROJECTNAME}-cli" "/usr/local/bin/${PROJECTNAME}-cli"
    if [ -f "/artifacts/${PROJECTNAME}-agent" ]; then
      cp "/artifacts/${PROJECTNAME}-agent" /usr/local/bin/
    fi
    chmod +x "/usr/local/bin/$PROJECTNAME" "/usr/local/bin/${PROJECTNAME}-cli"
    exec /matrix-run/matrix.sh "$PROJECTNAME" "$PROJECTORG" "$INTERNAL_NAME"
  '

echo "Docker tests completed successfully"

# ex: ts=2 sw=2 et filetype=sh
