#!/usr/bin/env bash
# Writes the local secret files that .env-example points at (LLD §8.1: every secret is a mounted file named by a *_FILE
# variable). Local development only: the values match docker-compose.yml, scripts/init-db.sql and
# scripts/pgbouncer/userlist.txt. .secrets/ is git-ignored.
#
# Run after `make docker-up`.
#
# Usage: bash scripts/dev-secrets.sh [secrets-dir]
# PGBOUNCER_ADDR and POSTGRES_ADDR override the compose defaults.
set -euo pipefail

DIR="${1:-.secrets}"
PGBOUNCER="${PGBOUNCER_ADDR:-localhost:6443}"   # docker-compose pgbouncer
POSTGRES="${POSTGRES_ADDR:-localhost:5443}"     # docker-compose postgres, direct

umask 077
mkdir -p "$DIR"

write() { printf '%s' "$2" > "$DIR/$1"; echo "wrote $DIR/$1"; }

# Pools through the pooler, one login per role (LLD §6.1).
write database_url           "postgres://cr_app:devpassword@${PGBOUNCER}/company_records?sslmode=disable"
write relay_database_url     "postgres://cr_relay:devpassword@${PGBOUNCER}/company_records?sslmode=disable"
write audit_database_url     "postgres://cr_audit_drainer:devpassword@${PGBOUNCER}/company_records?sslmode=disable"
write job_database_url       "postgres://cr_job:devpassword@${PGBOUNCER}/company_records?sslmode=disable"
# The migration runs directly against PostgreSQL as the superuser (LLD §8.1 item 4).
write migration_database_url "postgres://postgres:devpassword@${POSTGRES}/company_records?sslmode=disable"
# The OpenBao dev server root token (docker-compose.yml), read through OPENBAO_TOKEN_FILE.
write openbao_token          "dev-root-token"
