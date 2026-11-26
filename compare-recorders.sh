#!/bin/bash
set -euo pipefail
cd -- "$(dirname -- "$0")"
# Only disposable containers and synthetic coordinates are used.
network="owntracks-compare-$$"
original="sha256:8d48df647eb280bb94668658b7fc7ad3b47b9a7307e252aaf63d4c3681c6deaf"
containers=()
cleanup() {
  if ((${#containers[@]})); then docker rm -fv "${containers[@]}" >/dev/null 2>&1 || true; fi
  docker network rm "$network" >/dev/null 2>&1 || true
}
docker network create "$network" >/dev/null
trap cleanup EXIT
launch() {
  docker run -d --name "$network-$1" --cpus=1 --memory=256m --network "$network" "${@:2}" >/dev/null
  containers+=("$network-$1")
}
wait_http() {
  for _ in {1..30}; do
    if curl -fsS --max-time 1 "$1" >/dev/null 2>&1; then return; fi
    sleep 1
  done
  return 1
}
launch original -p 127.0.0.1::8083 "$original" --port 0 --http-host 0.0.0.0 --http-port 8083 --norevgeo --quiet
launch db --network-alias db -e POSTGRES_USER=bench -e POSTGRES_PASSWORD=benchmark postgres:18-alpine
for _ in {1..30}; do
  if docker exec "$network-db" pg_isready -h 127.0.0.1 -U bench >/dev/null 2>&1; then break; fi
  sleep 1
done
pg='postgres://bench:benchmark@db/bench?sslmode=disable'
docker run --rm --network "$network" -e GOOSE_DRIVER=postgres -e GOOSE_DBSTRING="$pg" owntracks-go-migrate up
launch go -p 127.0.0.1::8083 -e DATABASE_URL="$pg" \
  -e PGX_EXEC_MODE="${PGX_EXEC_MODE:-prepared}" owntracks-go-server
old="http://$(docker port "$network-original" 8083/tcp)"
new="http://$(docker port "$network-go" 8083/tcp)"
wait_http "$old/api/0/version"
wait_http "$new/healthz"
admin() { docker exec "$network-go" /usr/local/bin/recorder user "$@"; }
old_token=$(admin create bench)
if admin create bench >/dev/null 2>&1 || admin rotate missing >/dev/null 2>&1; then exit 1; fi
[[ $(curl -s -o /dev/null -w '%{http_code}' -u "bench:$old_token" "$new/api/0/version") == 200 ]]
token=$(admin rotate bench)
[[ $(curl -s -o /dev/null -w '%{http_code}' -u "bench:$old_token" "$new/api/0/version") == 401 ]]
BENCH_AUTHORIZATION="Basic $(printf 'bench:%s' "$token" | base64)"
OTHER_AUTHORIZATION="Basic $(printf 'other:%s' "$(admin create other)" | base64)"
export BENCH_AUTHORIZATION OTHER_AUTHORIZATION
printf '\nRecorder 1.0.7\n'
python3 bench-recorder.py "$old" "$@"
printf '\nGo + PostgreSQL\n'
python3 bench-recorder.py "$new" "$@"
python3 recorder-contract.py "$old" "$new"
