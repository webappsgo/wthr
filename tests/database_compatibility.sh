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
if ! command -v docker >/dev/null 2>&1; then
  printf 'Docker is required to run the database compatibility suite.\n' >&2
  exit 69
fi
if ! command -v openssl >/dev/null 2>&1; then
  printf 'OpenSSL is required to create the disposable MSSQL password.\n' >&2
  exit 69
fi

mkdir -p -- "$PROJECT_TMP_DIR/runs" "$PROJECT_TMP_DIR/go/mod" "$PROJECT_TMP_DIR/go/build"
RUN_DIR=$(mktemp -d "$PROJECT_TMP_DIR/runs/wthr-compat-XXXXXX")
chmod 0700 "$RUN_DIR"
RUN_ID=$(basename -- "$RUN_DIR" | tr -cd '[:alnum:]')
NETWORK="wthr-compat-$RUN_ID"
CONTAINERS=()
MSSQL_PASSWORD="Wthr$(openssl rand -hex 18)!"

cleanup() {
  status=$?
  trap - EXIT
  for container in "${CONTAINERS[@]}"; do
    if docker container inspect "$container" >/dev/null 2>&1; then
      if ! docker rm --force "$container" >/dev/null; then
        printf 'Failed to remove database compatibility container %s.\n' "$container" >&2
        status=1
      fi
    fi
  done
  if docker network inspect "$NETWORK" >/dev/null 2>&1; then
    if ! docker network rm "$NETWORK" >/dev/null; then
      printf 'Failed to remove database compatibility network %s.\n' "$NETWORK" >&2
      status=1
    fi
  fi
  if [[ -d "$RUN_DIR" ]] && ! rm -r -- "$RUN_DIR"; then
    printf 'Failed to remove database compatibility run directory %s.\n' "$RUN_DIR" >&2
    status=1
  fi
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

docker network create "$NETWORK" >/dev/null

start_container() {
  local name=$1
  shift
  CONTAINERS+=("$name")
  timeout -k 30 "${DOCKER_TIMEOUT:-3600}" docker run -d --name "$name" --network "$NETWORK" "$@" >/dev/null
}

wait_healthy() {
  local name=$1
  local deadline=$((SECONDS + ${DATABASE_START_TIMEOUT:-300}))
  local state
  while ((SECONDS < deadline)); do
    state=$(docker inspect --format '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$name" 2>/dev/null || true)
    case "$state" in
      healthy | running) return 0 ;;
      exited | dead)
        printf 'Database container %s stopped before becoming ready.\n' "$name" >&2
        return 1
        ;;
    esac
    sleep 2
  done
  printf 'Database container %s did not become ready.\n' "$name" >&2
  return 1
}

start_container "${RUN_ID}-postgres" \
  --health-cmd 'pg_isready -U postgres -d postgres' \
  --health-interval 5s --health-timeout 5s --health-retries 60 \
  -e POSTGRES_HOST_AUTH_METHOD=trust \
  postgres:16-alpine
start_container "${RUN_ID}-mysql" \
  --health-cmd 'mysqladmin ping -h 127.0.0.1 -uroot --silent' \
  --health-interval 5s --health-timeout 5s --health-retries 60 \
  -e MYSQL_ALLOW_EMPTY_PASSWORD=yes -e MYSQL_DATABASE=wthr \
  mysql:8.4
start_container "${RUN_ID}-mariadb" \
  --health-cmd 'healthcheck.sh --connect --innodb_initialized' \
  --health-interval 5s --health-timeout 5s --health-retries 60 \
  -e MARIADB_ALLOW_EMPTY_ROOT_PASSWORD=1 -e MARIADB_DATABASE=wthr \
  mariadb:11.5
start_container "${RUN_ID}-libsql" \
  --health-cmd 'wget -q -O /dev/null http://127.0.0.1:8080/health' \
  --health-interval 5s --health-timeout 5s --health-retries 60 \
  -e SQLD_NODE=primary \
  ghcr.io/tursodatabase/libsql-server:latest
start_container "${RUN_ID}-mssql" \
  --health-cmd "\"/opt/mssql-tools18/bin/sqlcmd\" -S localhost -U sa -P \"\$MSSQL_SA_PASSWORD\" -C -Q \"SELECT 1\"" \
  --health-interval 10s --health-timeout 5s --health-retries 60 \
  -e ACCEPT_EULA=Y -e MSSQL_SA_PASSWORD="$MSSQL_PASSWORD" \
  mcr.microsoft.com/mssql/server:2022-latest

for engine in postgres mysql mariadb libsql mssql; do
  wait_healthy "${RUN_ID}-${engine}"
done

timeout -k 30 "${DOCKER_TIMEOUT:-3600}" docker run --rm --network "$NETWORK" \
  --memory=4g --cpus=2 --cpu-shares=512 \
  --name "${RUN_ID}-driver-test" \
  -v "$PROJECT_DIR:/app" \
  -v "$PROJECT_TMP_DIR:$PROJECT_TMP_DIR" \
  -w /app \
  -e "TMPDIR=$RUN_DIR" \
  -e "GOMODCACHE=$PROJECT_TMP_DIR/go/mod" \
  -e "GOCACHE=$PROJECT_TMP_DIR/go/build" \
  -e WTHR_DATABASE_COMPATIBILITY=1 \
  -e "WTHR_COMPAT_POSTGRES_URL=postgres://postgres@${RUN_ID}-postgres:5432/postgres?sslmode=disable" \
  -e "WTHR_COMPAT_MYSQL_URL=mysql://root@${RUN_ID}-mysql:3306/wthr?parseTime=true" \
  -e "WTHR_COMPAT_MARIADB_URL=mariadb://root@${RUN_ID}-mariadb:3306/wthr?parseTime=true" \
  -e WTHR_COMPAT_MSSQL_URL="sqlserver://sa:${MSSQL_PASSWORD}%21@${RUN_ID}-mssql:1433?database=master&encrypt=disable" \
  -e "WTHR_COMPAT_LIBSQL_URL=http://${RUN_ID}-libsql:8080" \
  --user "$(id -u):$(id -g)" \
  casjaysdev/go:latest \
  go test -timeout 30m -run '^TestDatabaseCompatibilityManual$' ./src/database -count=1
