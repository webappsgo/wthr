#!/usr/bin/env bash
# shellcheck shell=bash
# - - - - - - - - - - - - - - - - - - - - - - - -
##@Version           :  202612131345-git
# @@Author           :  Jason Hempstead
# @@Contact          :  git-admin@casjaysdev.pro
# @@License          :  MIT
# @@ReadME           :  {scriptname --help | README.md}
# @@Copyright        :  Copyright: (c) 2026 Jason Hempstead, Casjays Developments
# @@Created          :  Thursday, August 13, 2026 19:24 EDT
# @@File             :  test-server.sh
# @@Description      :  Runs the wthr server in Docker with isolated temp data for manual testing
# @@Changelog        :  Bring script into CasjaysDev header and lint compliance
# @@TODO             :  none
# @@Other            :  none
# @@Resource         :  none
# @@Terminal App     :  yes
# @@sudo/root        :  no
# @@Template         :  shell/bash
# - - - - - - - - - - - - - - - - - - - - - - - -
# shellcheck disable=SC1001,SC1003,SC2001,SC2003,SC2016,SC2031,SC2090,SC2115,SC2120,SC2155,SC2199,SC2229,SC2317,SC2329
# - - - - - - - - - - - - - - - - - - - - - - - -
# Test script that runs the server in Docker with an isolated temp directory

VERSION="202612131345-git"
: "$VERSION"
set -eo pipefail

# Colors for output
GREEN='\033[0;32m'
BLUE='\033[0;34m'
YELLOW='\033[1;33m'
# No Color
NC='\033[0m'

PROJECTNAME=$(basename "$(cd -- "$(dirname -- "$0")/.." && pwd)")
PROJECTORG=$(basename "$(cd -- "$(dirname -- "$0")/../.." && pwd)")

INTERNAL_NAME=$(awk '/^[[:space:]]*internal_name:/ {print $2; exit}' "$(cd -- "$(dirname -- "$0")/.." && pwd)/IDEA.md")
INTERNAL_NAME="${INTERNAL_NAME:-$PROJECTNAME}"
PROJECT_TMP_DIR="${PROJECT_TMP_DIR:-${TMPDIR:-$HOME/.local/tmp}/${PROJECTORG}/${INTERNAL_NAME}}"
mkdir -p "$PROJECT_TMP_DIR/runs" "$PROJECT_TMP_DIR/go/bin" "$PROJECT_TMP_DIR/go/mod" "$PROJECT_TMP_DIR/go/build"
TEST_DIR=$(mktemp -d "$PROJECT_TMP_DIR/runs/${INTERNAL_NAME}-XXXXXX")
PORT="${PORT:-3053}"
CONTAINER_NAME="${PROJECTNAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')"
BUILD_CONTAINER_NAME="${PROJECTNAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')"

echo -e "${BLUE}🧪 Weather Service Test Server${NC}"
echo -e "${BLUE}================================${NC}"
echo -e "Test directory: ${YELLOW}$TEST_DIR${NC}"
echo ""

# Cleanup function
__cleanup() {
  echo ""
  echo -e "${YELLOW}🧹 Cleaning up...${NC}"
  if [ -n "${CONTAINER_STARTED:-}" ]; then
    docker rm --force "$CONTAINER_NAME" >/dev/null 2>&1 || true
  fi
  if [ "$KEEP_TEMP" != "1" ]; then
    if [ -d "$TEST_DIR" ]; then
      rm -r -- "$TEST_DIR"
    fi
    echo -e "${GREEN}✅ Temp directory removed${NC}"
  else
    echo -e "${YELLOW}📁 Temp directory kept: $TEST_DIR${NC}"
  fi
}

trap __cleanup EXIT INT TERM

PROJECT_ROOT=$(cd -- "$(dirname -- "$0")/.." && pwd)
BINARY="$PROJECT_TMP_DIR/go/bin/$PROJECTNAME"
if ! command -v docker >/dev/null 2>&1; then
  echo "ERROR: Docker is required to run the test server." >&2
  exit 69
fi

# AI.md PART 29: the host has no Go toolchain, every build runs in casjaysdev/go:latest
if [ ! -x "$BINARY" ]; then
  echo -e "${BLUE}🔨 Building binary in Docker...${NC}"
  GO_CACHE="${GO_CACHE:-$PROJECT_TMP_DIR/go/mod}"
  GO_BUILD="${GO_BUILD:-$PROJECT_TMP_DIR/go/build}"
  mkdir -p "$GO_CACHE" "$GO_BUILD" "$(dirname -- "$BINARY")"
  docker run --rm \
    --name "$BUILD_CONTAINER_NAME" \
    --memory=4g --cpus=2 --cpu-shares=512 \
    -v "$PROJECT_ROOT:/build:ro" \
    -v "$PROJECT_TMP_DIR:$PROJECT_TMP_DIR" \
    -v "$GO_CACHE:/usr/local/share/go/pkg/mod" \
    -v "$GO_BUILD:/usr/local/share/go/cache" \
    -w /build \
    -e CGO_ENABLED=0 \
    -e GOFLAGS=-buildvcs=false \
    -e GOMODCACHE=/usr/local/share/go/pkg/mod \
    -e GOCACHE=/usr/local/share/go/cache \
    -e PROJECT_TMP_DIR="$PROJECT_TMP_DIR" \
    casjaysdev/go:latest \
    go build -mod=readonly -trimpath -ldflags '-s -w' -o "$BINARY" ./src || {
    echo -e "${YELLOW}❌ Build failed${NC}"
    exit 1
  }
fi

# Start the server in a resource-limited container with isolated data.
echo -e "${BLUE}🚀 Starting server...${NC}"
chmod 0711 "$TEST_DIR"
timeout -k 10 60 docker run --detach --rm --no-healthcheck \
  --name "$CONTAINER_NAME" \
  --memory=2g --cpus=2 --cpu-shares=512 \
  --publish "127.0.0.1:$PORT:$PORT" \
  --volume "$BINARY:/app/$PROJECTNAME:ro" \
  --volume "$TEST_DIR:/data" \
  --entrypoint "/app/$PROJECTNAME" \
  alpine:latest --port "$PORT" --data /data >/dev/null
CONTAINER_STARTED=1

# Wait for server to start
echo -e "${BLUE}⏳ Waiting for server...${NC}"
for ((attempt = 1; attempt <= 30; attempt++)); do
  if curl -q -LSsf "http://localhost:$PORT/server/healthz" >/dev/null 2>&1; then
    echo -e "${GREEN}✅ Server is ready!${NC}"
    break
  fi
  sleep 0.5
done

# Display information
echo ""
echo -e "${GREEN}🌤️  Server running at: ${YELLOW}http://localhost:$PORT${NC}"
echo -e "${GREEN}📊 Health check: ${YELLOW}http://localhost:$PORT/server/healthz${NC}"
echo -e "${GREEN}📝 API docs: ${YELLOW}http://localhost:$PORT/server/docs/swagger${NC}"
echo -e "${GREEN}📁 Data directory: ${YELLOW}$TEST_DIR${NC}"
echo -e "${GREEN}📋 Server log: ${YELLOW}docker logs $CONTAINER_NAME${NC}"
echo ""
echo -e "${BLUE}Press Ctrl+C to stop the server${NC}"
echo ""

# Follow logs
docker logs --follow "$CONTAINER_NAME"

# ex: ts=2 sw=2 et filetype=sh
