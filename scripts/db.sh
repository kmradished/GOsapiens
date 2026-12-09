#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

psql_db() {
  docker compose exec -T db sh -c \
    'exec psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -v ON_ERROR_STOP=1 "$@"' sh "$@"
}

# Только БД выбранного Compose-проекта.
case "${1:-}" in
  migrate)
    psql_db -c 'CREATE TABLE IF NOT EXISTS schema_migrations (version text PRIMARY KEY)'
    for sql_file in sql/[0-9][0-9][0-9].sql; do
      version=$(basename "$sql_file" .sql)
      applied=$(psql_db -At -v version="$version" <<'SQL'
SELECT count(*) FROM schema_migrations WHERE version = :'version';
SQL
      )
      if [[ "$applied" == 1 ]]; then continue; fi
      # Принять уже работающую схему ЛР4 без удаления её данных.
      if [[ "$version" == 001 ]] && [[ "$(psql_db -Atc "SELECT to_regclass('public.profiles') IS NOT NULL")" == t ]]; then
        psql_db <<'SQL'
BEGIN;
SELECT p.id, p.version, p.active, pair.left_liked, pair.right_liked,
       pair.left_blocked, pair.right_blocked, m.active
FROM profiles p, pairs pair, matches m LIMIT 0;
INSERT INTO schema_migrations (version) VALUES ('001');
COMMIT;
SQL
      else
        {
          printf 'BEGIN;\n'
          sed '/^BEGIN;$/d; /^COMMIT;$/d' "$sql_file"
          printf "\nINSERT INTO schema_migrations (version) VALUES ('%s');\nCOMMIT;\n" "$version"
        } | psql_db
      fi
      printf 'Applied %s\n' "$sql_file"
    done
    ;;
  reset) psql_db < sql/reset.sql ;;
  *) printf 'Usage: bash scripts/db.sh migrate|reset\n' >&2; exit 1 ;;
esac
