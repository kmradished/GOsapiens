#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

# Только отдельный тестовый проект с новыми volumes и случайными портами.
export COMPOSE_PROJECT_NAME="gosapiens-check-${GITHUB_RUN_ID:-local}-$$"
export DB_PORT=0 BACKEND_PORT=18080 PROFILE_PORT=0 RANKING_PORT=0
export POSTGRES_USER=gosapiens POSTGRES_PASSWORD=gosapiens POSTGRES_DB=gosapiens
export STARTUP_TIMEOUT=3s COMMAND_TIMEOUT=700ms SHUTDOWN_TIMEOUT=3s
export RANKING_TIMEOUT=200ms PROBE_INTERVAL=1s PROBE_TIMEOUT=300ms
export READY_TTL=3s RECOVERY_THRESHOLD=2
export MAX_ACTIVE_REQUESTS=4 MAX_QUEUED_REQUESTS=8 DB_MAX_CONNS=8
body=$(mktemp)
headers=$(mktemp)
logs=$(mktemp)
cleanup() {
  code=$?
  if [[ "$code" != 0 ]]; then docker compose logs --no-color >&2 || true; fi
  docker compose down --volumes --remove-orphans
  rm -f "$body" "$headers" "$logs"
  exit "$code"
}
trap cleanup EXIT

request() {
  local expected=$1 method=$2 path=$3 actor=${4:-} data=${5:-} status
  local args=()
  if [[ -n "$actor" ]]; then args+=(-H "X-Demo-User: $actor"); fi
  if [[ -n "$data" ]]; then args+=(-H 'Content-Type: application/json' --data "$data"); fi
  status=$(curl --noproxy '*' --silent --show-error --max-time 5 -D "$headers" -o "$body" \
    -w '%{http_code}' -X "$method" "${app_url}${path}" "${args[@]}")
  printf '%s %s -> %s\n' "$method" "$path" "$status"
  if [[ "$status" != "$expected" ]]; then cat "$body" >&2; exit 1; fi
}

field() {
  python3 - "$body" "$1" "$2" <<'PY'
import json, sys
with open(sys.argv[1]) as f:
    body = json.load(f)
key, expected = sys.argv[2], json.loads(sys.argv[3])
if key not in body or body[key] != expected:
    raise SystemExit(f'{key}: got {body.get(key)!r}, expected {expected!r}')
PY
}

recommendations() {
  local fallback=$1 offset=$2 expected_ids=$3
  request 200 GET "/v1/me/recommendations?interest=Dune&limit=2&offset=$offset" u1
  field fallback "$fallback"
  field partial false
  field limit 2
  field offset "$offset"
  python3 - "$body" "$expected_ids" <<'PY'
import json, sys
with open(sys.argv[1]) as f:
    items = json.load(f)["items"]
expected = [{"candidate_id": id, "common_movies": ["Dune"], "common_music": [], "common_books": []}
            for id in json.loads(sys.argv[2])]
if items != expected:
    raise SystemExit(f'cards: got {items!r}, expected {expected!r}')
PY
}

wait_ready() {
  local status=$1 ranking=${2:-} until=$((SECONDS + 40)) actual
  while (( SECONDS < until )); do
    actual=$(curl --noproxy '*' --silent --show-error --max-time 2 -o "$body" -w '%{http_code}' "$app_url/readyz" || true)
    if [[ "$actual" == "$status" ]]; then
      if [[ -z "$ranking" ]] || field ranking "$ranking" 2>/dev/null; then
        printf 'readyz -> %s ranking=%s\n' "$actual" "${ranking:-any}"
        return
      fi
    fi
    sleep 0.2
  done
  printf 'Readiness did not reach %s/%s\n' "$status" "$ranking" >&2
  cat "$body" >&2
  exit 1
}

psql_db() {
  docker compose exec -T db psql -U gosapiens -d gosapiens -v ON_ERROR_STOP=1 "$@"
}

docker version
docker compose version
docker compose config --quiet
docker compose up -d --build backend ranking
app_url="http://127.0.0.1:18080"

# TCP/Ping доступны, но рабочей схемы ещё нет.
wait_ready 503
request 200 GET /healthz
field status '"ok"'
psql_db -Atc 'SELECT 1'
request 503 GET /v1/me/pairs/u2 u1
bash scripts/db.sh migrate
bash scripts/db.sh reset
wait_ready 200 true
profile_url="http://$(docker compose port profile-api 8081)"
profile_request() {
  local expected=$1 method=$2 path=$3 status
  status=$(curl --noproxy '*' --silent --show-error --max-time 5 -o "$body" -w '%{http_code}' -X "$method" "${profile_url}${path}")
  printf 'Profile API %s %s -> %s\n' "$method" "$path" "$status"
  [[ "$status" == "$expected" ]]
}
profile_request 200 GET /profiles/u1
field active true
profile_request 404 GET /profiles/u8
psql_db -c "INSERT INTO profiles (id, name, movies, position) VALUES ('u8', 'u8', ARRAY['Dune'], 8)"
profile_request 200 GET /profiles/u8
field id '"u8"'
field active true
request 200 PUT /v1/me/likes/u8 u1
field changed true
psql_db -c "UPDATE profiles SET active = false WHERE id = 'u4'"
profile_request 200 GET /profiles/u4
field id '"u4"'
field active false
request 409 PUT /v1/me/likes/u4 u1
field code '"inactive_profile"'
# Возвращаем исходные фикстуры перед остальным сценарием
bash scripts/db.sh reset
for mode in missing error slow large; do
  case "$mode" in
    missing) status=404; code=profile_not_found ;;
    slow) status=504; code=dependency_timeout ;;
    *) status=502; code=dependency_unavailable ;;
  esac
  profile_request 204 PUT "/_mode/$mode"
  request "$status" PUT /v1/me/likes/u2 u1
  field code "\"$code\""
  [[ "$(psql_db -Atc "SELECT count(*) FROM pairs WHERE left_id='u1' AND right_id='u2'")" == 0 ]]
done
profile_request 204 PUT /_mode/ok
recommendations false 0 '["u2","u4"]'
recommendations false 2 '["u5","u6"]'

request 200 PUT /v1/me/likes/u2 u1
field changed true
request 200 PUT /v1/me/likes/u1 u2
field matched_now true
request 200 GET /v1/me/pairs/u2 u1
field matched true

# Состояние схемы ЛР4 до появления журнала миграций, без потери бизнес-записи.
psql_db -c 'DROP TABLE schema_migrations'
bash scripts/db.sh migrate
bash scripts/db.sh migrate
request 200 GET /v1/me/pairs/u2 u1
field matched true
[[ "$(psql_db -Atc "SELECT count(*) FROM matches WHERE left_id='u1' AND right_id='u2'")" == 1 ]]

docker compose stop ranking
wait_ready 200 false
recommendations true 0 '["u4","u5"]'
recommendations true 2 '["u6"]'
request 200 GET /v1/me/pairs/u2 u1
field matched true
docker compose start ranking
wait_ready 200 true
recommendations false 0 '["u4","u5"]'
recommendations false 2 '["u6"]'

docker compose stop db
request 503 GET /v1/me/pairs/u2 u1
request_id=$(awk 'tolower($1)=="x-request-id:" {gsub("\r", "", $2); print $2}' "$headers")
[[ -n "$request_id" ]]
wait_ready 503
request 200 GET /healthz
docker compose logs --no-color backend > "$logs"
grep -F "\"request_id\":\"$request_id\"" "$logs"
docker compose start db
wait_ready 200 true
request 200 GET /v1/me/pairs/u2 u1
field matched true

docker compose up -d --force-recreate backend
app_url="http://127.0.0.1:18080"
wait_ready 200 true
request 200 GET /v1/me/pairs/u2 u1
field matched true
request 200 PUT /v1/me/likes/u2 u1
field changed false
field matched true

if docker compose run --rm --no-deps -e MAX_ACTIVE_REQUESTS=0 backend > "$logs" 2>&1; then
  printf 'Invalid request limit was accepted\n' >&2; exit 1
fi
grep -F MAX_ACTIVE_REQUESTS "$logs"
if docker compose run --rm --no-deps -e DATABASE_URL= backend > "$logs" 2>&1; then
  printf 'Missing DATABASE_URL was accepted\n' >&2; exit 1
fi
grep -F 'DATABASE_URL is required' "$logs"
printf 'Lifecycle smoke passed.\n'
