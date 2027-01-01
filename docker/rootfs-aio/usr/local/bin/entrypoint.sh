#!/usr/bin/env bash
# shellcheck shell=bash
# - - - - - - - - - - - - - - - - - - - - - - - - -
##@Version           :  202612160613-git
# @@Author           :  Jason Hempstead
# @@Contact          :  git-admin@casjaysdev.pro
# @@License          :  WTFPL
# @@ReadME           :  {scriptname --help | README.md}
# @@Copyright        :  Copyright: (c) 2026 Jason Hempstead, Casjays Developments
# @@Created          :  Wednesday, December 16, 2026 06:13 EST
# @@File             :  entrypoint.sh
# @@Description      :  Initialize bundled PostgreSQL credentials and start AIO services
# @@Changelog        :  Add the AI.md-defined AIO overlay entrypoint
# @@TODO             :  none
# @@Other            :  none
# @@Resource         :  none
# @@Terminal App     :  no
# @@sudo/root        :  yes
# @@Template         :  shell/bash
# - - - - - - - - - - - - - - - - - - - - - - - - -
# shellcheck disable=SC1001,SC1003,SC2001,SC2003,SC2016,SC2031,SC2090,SC2115,SC2120,SC2155,SC2199,SC2229,SC2317,SC2329
# - - - - - - - - - - - - - - - - - - - - - - - - -
APPNAME="${0##*/}"
VERSION="202612160613-git"
set -eo pipefail

ENTRYPOINT_PG_BIN="/usr/local/lib/postgresql-bin"
APP_NAME="wthr"
ENTRYPOINT_DB_NAME="${DB_NAME:-wthr}"
ENTRYPOINT_DB_USER="${DB_USER:-wthr}"
ENTRYPOINT_DB_PASSWORD="${DB_PASSWORD:-}"

__sql_identifier() {
  local value="${1//\"/\"\"}"
  printf '"%s"' "${value}"
}

__sql_literal() {
  local value="${1//\'/\'\'}"
  printf "'%s'" "${value}"
}

__init_postgres() {
  mkdir -p /data/db/postgres /data/db/valkey /data/log/postgres /run/postgresql /run/valkey
  chown -R postgres:postgres /data/db/postgres /data/log/postgres /run/postgresql
  chmod 700 /data/db/postgres
  chmod 755 /run/valkey

  if [ ! -f /data/db/postgres/PG_VERSION ]; then
    printf '%s\n' "Initializing PostgreSQL database..."
    su - postgres -c "${ENTRYPOINT_PG_BIN}/initdb --auth-local=trust -D /data/db/postgres"
    cp /usr/share/wthr/postgres/postgresql.conf /data/db/postgres/postgresql.conf
    su - postgres -c "${ENTRYPOINT_PG_BIN}/pg_ctl -D /data/db/postgres -l /data/log/postgres/init.log start"
    sleep 3

    if [ -z "${ENTRYPOINT_DB_PASSWORD}" ]; then
      ENTRYPOINT_DB_PASSWORD="$(openssl rand -hex 24)"
    fi
    (umask 077; printf '%s' "${ENTRYPOINT_DB_PASSWORD}" > /data/db/postgres/app-password)

    local db_name_sql db_user_sql db_password_sql
    db_name_sql="$(__sql_identifier "${ENTRYPOINT_DB_NAME}")"
    db_user_sql="$(__sql_identifier "${ENTRYPOINT_DB_USER}")"
    db_password_sql="$(__sql_literal "${ENTRYPOINT_DB_PASSWORD}")"
    su - postgres -c "${ENTRYPOINT_PG_BIN}/psql -v ON_ERROR_STOP=1" <<SQL
CREATE ROLE ${db_user_sql} LOGIN PASSWORD ${db_password_sql};
CREATE DATABASE ${db_name_sql} OWNER ${db_user_sql};
GRANT ALL PRIVILEGES ON DATABASE ${db_name_sql} TO ${db_user_sql};
SQL

    sed -i 's/^local[[:space:]]\+all[[:space:]]\+all[[:space:]]\+.*/local   all   all   scram-sha-256/' /data/db/postgres/pg_hba.conf
    su - postgres -c "${ENTRYPOINT_PG_BIN}/pg_ctl -D /data/db/postgres stop"
  fi

  if [ ! -f /data/db/postgres/app-password ]; then
    printf '%s\n' "PostgreSQL credential file is missing; refusing to start with an unknown password." >&2
    exit 1
  fi
	  ENTRYPOINT_DB_PASSWORD="$(</data/db/postgres/app-password)"
  export DB_TYPE="postgres" DB_HOST="unix:///run/postgresql" DB_NAME="${ENTRYPOINT_DB_NAME}" DB_USER="${ENTRYPOINT_DB_USER}" DB_PASSWORD="${ENTRYPOINT_DB_PASSWORD}"
  export CACHE_URL="unix:///run/valkey/valkey.sock"
}

__main() {
  export CONFIG_DIR="${CONFIG_DIR:-/config/${APP_NAME}}"
  export DATA_DIR="${DATA_DIR:-/data/${APP_NAME}}"
  export CACHE_DIR="${CACHE_DIR:-/data/${APP_NAME}/cache}"
  export LOG_DIR="${LOG_DIR:-/data/log/${APP_NAME}}"
  export DATABASE_DIR="${DATABASE_DIR:-/data/db/sqlite}"
  export BACKUP_DIR="${BACKUP_DIR:-/data/backups/${APP_NAME}}"
  if [ -n "${TZ:-}" ]; then
    ln -snf "/usr/share/zoneinfo/${TZ}" /etc/localtime
    printf '%s\n' "${TZ}" > /etc/timezone
  fi
  __init_postgres
  exec /usr/bin/supervisord -c /etc/supervisor/supervisord.conf
}

__main "$@"
# ex: ts=2 sw=2 et filetype=sh
