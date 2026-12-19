#!/usr/bin/env bash
# Use private, disposable Postgres data. Never run migrations on a developer's database.
set -euo pipefail
cd "$(dirname "$0")/.."
for tool in go initdb pg_ctl psql; do
  command -v "$tool" >/dev/null || { echo "Put $tool on PATH before running this script." >&2; exit 1; }
done

work="$(mktemp -d /tmp/weave-demo.XXXXXXXX)"
cleanup() {
  if [ -f "$work/db/postmaster.pid" ]; then
    pg_ctl -D "$work/db" -m fast -w stop >/dev/null
  fi
  rm -rf -- "$work"
}
trap cleanup EXIT
initdb -U weave_demo -A trust --locale=C --encoding=UTF8 -D "$work/db" >/dev/null
pg_ctl -D "$work/db" -o "-h '' -k $work" -l "$work/server.log" -w start >/dev/null
export WEAVE_TEST_DATABASE_URL="host=$work dbname=postgres user=weave_demo sslmode=disable"
for migration in src/migrations/*.up.sql; do
  psql "$WEAVE_TEST_DATABASE_URL" -X -v ON_ERROR_STOP=1 -f "$migration" >/dev/null
done
export WEAVE_LOCAL_DEMO=1
go test -v -run '^TestGoogleDemo$' -timeout 0 -count=1 ./src/internal/echo
