#!/usr/bin/env bash
# shellcheck shell=bash
# - - - - - - - - - - - - - - - - - - - - - - - -
##@Version           :  202612190200-git
# @@Author           :  Jason Hempstead
# @@Contact          :  git-admin@casjaysdev.pro
# @@License          :  MIT
# @@ReadME           :  tests/README.md
# @@Copyright        :  Copyright: (c) 2026 Jason Hempstead, Casjays Developments
# @@Created          :  Sunday, December 13, 2026 12:00 EDT
# @@File             :  image.sh
# @@Description      :  Verify the required runtime tools and health contract of a built image
# @@Changelog        :  Clean app-owned data before removing image-check run directories
# @@TODO             :  none
# @@Other            :  none
# @@Resource         :  none
# @@Terminal App     :  yes
# @@sudo/root        :  no
# @@Template         :  shell/bash
# - - - - - - - - - - - - - - - - - - - - - - - -
# AI.md PART 27/28: image check after each local image build and in CI
VERSION="202612190200-git"
: "$VERSION"
set -eo pipefail

if [ "$#" -ne 1 ]; then
  printf '%s: expected exactly one image argument\n' "${0##*/}" >&2
  printf 'Usage: %s <image>\n' "${0##*/}" >&2
  exit 2
fi

for tool in docker curl jq; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    printf 'ERROR: required image-check tool not found: %s\n' "$tool" >&2
    exit 69
  fi
done

PROJECT_ROOT=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
PROJECT_NAME=$(basename -- "$PROJECT_ROOT")
PROJECT_ORG=$(basename -- "$(dirname -- "$PROJECT_ROOT")")
INTERNAL_NAME=$(awk '/^[[:space:]]*internal_name:/ {print $2; exit}' "$PROJECT_ROOT/IDEA.md")
INTERNAL_NAME="${INTERNAL_NAME:-$PROJECT_NAME}"
PROJECT_TMP_DIR="${PROJECT_TMP_DIR:-${TMPDIR:-$HOME/.local/tmp}/${PROJECT_ORG}/${INTERNAL_NAME}}"
IMAGE=$1
SUFFIX=$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')
CHECK_CONTAINER="${PROJECT_NAME}-${SUFFIX}"
APP_CONTAINER="${PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')"
CLEANUP_CONTAINER="${PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')"
RUN_DIR=
APP_CREATED=0

__print_app_logs() {
  {
    docker logs "$APP_CONTAINER" 2>&1
    docker exec "$APP_CONTAINER" sh -c '
      for file in /data/log/app.log /data/log/valkey.log /data/log/postgres/postgresql.log; do
        if [ -r "$file" ]; then
          printf "\\n--- %s ---\\n" "$file"
          cat "$file"
        fi
      done
    ' 2>/dev/null || true
  } | sed -E 's/((token|password|secret|key)[[:space:]":=]+)[[:alnum:]_-]{8,}/\1xxxxx/Ig'
}

__cleanup() {
  local status="${1:-$?}"
  trap - EXIT INT TERM
  if [ "$APP_CREATED" -eq 1 ]; then
    if ! docker rm --force "$APP_CONTAINER" >/dev/null; then
      printf 'ERROR: failed to remove image-check container %s.\n' "$APP_CONTAINER" >&2
      status=1
    fi
  fi
  if [ -n "$RUN_DIR" ] && [ -d "$RUN_DIR" ]; then
    if [ "$APP_CREATED" -eq 1 ] && ! docker run --rm --no-healthcheck \
      --name "$CLEANUP_CONTAINER" --user 0:0 \
      --volume "$RUN_DIR:/cleanup" --entrypoint sh "$IMAGE" \
      -c 'rm -r -- /cleanup/config /cleanup/data'; then
      printf 'ERROR: failed to remove app-owned image-check data at %s.\n' "$RUN_DIR" >&2
      status=1
    fi
    if [ -d "$RUN_DIR" ] && ! rm -r -- "$RUN_DIR"; then
      printf 'ERROR: failed to remove image-check run directory at %s.\n' "$RUN_DIR" >&2
      status=1
    fi
  fi
  exit "$status"
}
trap '__cleanup $?' EXIT
trap '__cleanup 130' INT
trap '__cleanup 143' TERM

umask 077
mkdir -p "$PROJECT_TMP_DIR/runs"
chmod 0700 "$PROJECT_TMP_DIR" "$PROJECT_TMP_DIR/runs"
RUN_DIR=$(mktemp -d "$PROJECT_TMP_DIR/runs/${INTERNAL_NAME}-XXXXXX")
chmod 0700 "$RUN_DIR"
mkdir -m 0755 "$RUN_DIR/config" "$RUN_DIR/data"

docker run --rm --no-healthcheck --name "$CHECK_CONTAINER" \
  --memory=2g --cpus=2 \
  --entrypoint sh "$IMAGE" -c \
  'for command in bash curl tor i2pd tini; do command -v "$command" >/dev/null || exit 1; done'

docker create --no-healthcheck --name "$APP_CONTAINER" \
  --memory=2g --cpus=2 \
  --volume "$RUN_DIR/config:/config" \
  --volume "$RUN_DIR/data:/data" \
  "$IMAGE" >/dev/null
APP_CREATED=1
docker start "$APP_CONTAINER" >/dev/null

HEALTH_URL="http://127.0.0.1:80/api/v1/server/healthz"
TOR_STATUS=
HTTP_STATUS=000
DEADLINE=$((SECONDS + 180))

while ((SECONDS < DEADLINE)); do
  if [ "$(docker inspect -f '{{.State.Running}}' "$APP_CONTAINER" 2>/dev/null || true)" != true ]; then
    printf 'ERROR: %s container stopped before its health endpoint became ready.\n' "$IMAGE" >&2
    __print_app_logs >&2 || true
    exit 1
  fi
  RESPONSE_WITH_STATUS=$(docker exec "$APP_CONTAINER" curl -q --silent --show-error --max-time 1 \
    -w '\n%{http_code}' -H 'Accept: application/json' "$HEALTH_URL" 2>/dev/null || true)
  HTTP_STATUS=${RESPONSE_WITH_STATUS##*$'\n'}
  HTTP_STATUS=${HTTP_STATUS:-000}
  RESPONSE=${RESPONSE_WITH_STATUS%$'\n'*}
  TOR_STATUS=$(printf '%s' "$RESPONSE" | jq -r '.features.tor.status // empty' 2>/dev/null || true)
  case "$TOR_STATUS" in
    healthy)
      printf 'Image %s passed the runtime tool and Tor health checks.\n' "$IMAGE"
      exit 0
      ;;
    error)
      printf 'ERROR: %s reports Tor status error.\n' "$IMAGE" >&2
      __print_app_logs >&2 || true
      exit 1
      ;;
  esac
  sleep 1
done

case "$TOR_STATUS" in
  starting | unavailable)
    if docker exec "$APP_CONTAINER" curl -q --silent --show-error --max-time 5 https://example.com/ >/dev/null 2>&1; then
      printf 'ERROR: outbound network is available but %s Tor status is %s after 180 seconds.\n' "$IMAGE" "$TOR_STATUS" >&2
      __print_app_logs >&2 || true
      exit 1
    fi
    if [ "${REQUIRE_OVERLAY:-0}" = 1 ]; then
      printf 'ERROR: %s Tor status is %s after 180 seconds.\n' "$IMAGE" "$TOR_STATUS" >&2
      __print_app_logs >&2 || true
      exit 1
    fi
    printf 'SKIP: no outbound network; %s Tor status is %s after 180 seconds.\n' "$IMAGE" "$TOR_STATUS" >&2
    ;;
  *)
    printf 'ERROR: %s health endpoint returned no valid Tor status (HTTP %s).\n' "$IMAGE" "$HTTP_STATUS" >&2
    __print_app_logs >&2 || true
    exit 1
    ;;
esac

# ex: ts=2 sw=2 et filetype=sh
