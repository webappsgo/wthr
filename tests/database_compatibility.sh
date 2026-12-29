#!/usr/bin/env bash
# shellcheck shell=bash
set -euo pipefail

SCRIPT_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
PROJECT_DIR=$(dirname -- "$SCRIPT_DIR")
PROJECT_TMP_DIR=${PROJECT_TMP_DIR:-${TMPDIR:-$HOME/.local/tmp}/webappsgo/wthr}
case "$PROJECT_TMP_DIR" in
  "$PROJECT_DIR" | "$PROJECT_DIR"/*)
    printf 'PROJECT_TMP_DIR must be outside the project checkout.\n' >&2
    exit 2
    ;;
esac

missing=0
for variable in WTHR_COMPAT_POSTGRES_URL WTHR_COMPAT_MYSQL_URL WTHR_COMPAT_MARIADB_URL WTHR_COMPAT_MSSQL_URL WTHR_COMPAT_LIBSQL_URL; do
  if [[ -z "${!variable:-}" ]]; then
    printf '%s is required for the database compatibility suite.\n' "$variable" >&2
    missing=1
  fi
done
if ((missing)); then
  exit 2
fi
if ! command -v docker >/dev/null 2>&1; then
  printf 'Docker is required to run the database compatibility suite.\n' >&2
  exit 69
fi

mkdir -p -- "$PROJECT_TMP_DIR/runs" "$PROJECT_TMP_DIR/go/mod" "$PROJECT_TMP_DIR/go/build"
RUN_DIR=$(mktemp -d "$PROJECT_TMP_DIR/runs/wthr-XXXXXX")
chmod 0700 "$RUN_DIR"

cleanup() {
  status=$?
  trap - EXIT
  if [[ -d "$RUN_DIR" ]] && ! rm -r -- "$RUN_DIR"; then
    printf 'Failed to remove database compatibility run directory %s.\n' "$RUN_DIR" >&2
    status=1
  fi
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

timeout -k 30 "${DOCKER_TIMEOUT:-3600}" docker run --rm --no-healthcheck --network host \
  --memory=4g --cpus=2 --cpu-shares=512 \
  --name "wthr-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')" \
  -v "$PROJECT_DIR:/app" \
  -v "$PROJECT_TMP_DIR:$PROJECT_TMP_DIR" \
  -w /app \
  -e "TMPDIR=$RUN_DIR" \
  -e "GOMODCACHE=$PROJECT_TMP_DIR/go/mod" \
  -e "GOCACHE=$PROJECT_TMP_DIR/go/build" \
  -e WTHR_DATABASE_COMPATIBILITY=1 \
  -e WTHR_COMPAT_POSTGRES_URL \
  -e WTHR_COMPAT_MYSQL_URL \
  -e WTHR_COMPAT_MARIADB_URL \
  -e WTHR_COMPAT_MSSQL_URL \
  -e WTHR_COMPAT_LIBSQL_URL \
  -e WTHR_COMPAT_LIBSQL_TOKEN \
  casjaysdev/go:latest \
  go test -timeout 30m -run '^TestDatabaseCompatibilityManual$' ./src/database -count=1
