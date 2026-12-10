#!/usr/bin/env bash
# Runs the compose example (hub/deploy/compose) the way docs/hub/install.md tells to, in a
# copy of it, and checks what the docs promise: HTTPS through nginx with a certificate from
# files, /metrics kept inside, a backup that opens, a restore that the hub starts on.
#
#   FLAGMAN_HUB_IMAGE=flagman-hub:ci hub/testdata/compose-check.sh
#
# Needs docker with compose, openssl, curl and python3. Uses ports 18443 and 18080.
set -euo pipefail

: "${FLAGMAN_HUB_IMAGE:?set FLAGMAN_HUB_IMAGE to the image to run}"
export FLAGMAN_HUB_IMAGE FLAGMAN_HTTPS_PORT=18443 FLAGMAN_HTTP_PORT=18080
# busybox for the restore step, the same as in install.md
busybox=busybox:1.37@sha256:a7dbc319b1438115a207e11930dc4bb3e643dcb3ec0bdd694bb36cd8fad289ec

here=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d)
cp "$here/deploy/compose/compose.yaml" "$here/deploy/compose/nginx.conf" "$here/deploy/compose/hub.env.example" "$work/"
cd "$work"
cleanup() {
  status=$?
  if [ $status -ne 0 ]; then docker compose logs --no-color || true; fi
  docker compose down -v --remove-orphans >/dev/null 2>&1 || true
  rm -rf "$work"
  exit $status
}
trap cleanup EXIT

step() { printf '\n== %s\n' "$*"; }

step "certificate and key from files"
mkdir tls secrets backups
# the hub (uid 65532) writes backups here; install.md uses chown, the test has no root
chmod 777 backups
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 1 \
  -subj /CN=localhost -addext subjectAltName=DNS:localhost \
  -keyout tls/hub.key -out tls/hub.crt 2>/dev/null
# nginx in the image runs as uid 101, the hub as 65532 (install.md, step 3 and 4)
chmod 644 tls/hub.crt tls/hub.key

step "settings"
sed -e "s#https://flagman.example.com#https://localhost:$FLAGMAN_HTTPS_PORT#" hub.env.example > hub.env
printf 'not-a-real-secret' > secrets/oidc-client-secret
chmod 644 secrets/oidc-client-secret

step "start"
docker compose up -d --wait
https() { curl -fsS --retry 10 --retry-all-errors --retry-delay 1 --cacert tls/hub.crt "$@"; }
base=https://localhost:$FLAGMAN_HTTPS_PORT

step "the hub answers through nginx"
test "$(https "$base/healthz")" = ok
test "$(https "$base/readyz")" = ok
info=$(https "$base/api/v1/info")
grep -q '"base_url":"https://localhost:18443"' <<<"$info"
headers=$(https -I "$base/healthz")
grep -qi '^strict-transport-security:' <<<"$headers"
code=$(curl -s -o /dev/null -w '%{http_code} %{redirect_url}' "http://localhost:$FLAGMAN_HTTP_PORT/signin")
echo "http: $code"
case $code in "308 https://localhost/signin") ;; *) echo "plain HTTP must redirect to HTTPS"; exit 1 ;; esac

step "/metrics only inside the network"
for p in /metrics //metrics /%6detrics; do
  code=$(curl -s -o /dev/null -w '%{http_code}' --cacert tls/hub.crt "$base$p")
  echo "$p through nginx: $code"
  test "$code" = 404
done
network=$(docker inspect -f '{{range $k, $v := .NetworkSettings.Networks}}{{$k}}{{end}}' "$(docker compose ps -q hub)")
docker run --rm --network "$network" "$busybox" wget -qO- http://hub:8080/metrics > metrics.txt
grep -E '^flagman_hub_(build_info|database_size_bytes|http_requests_total)' metrics.txt
grep -q '^flagman_hub_database_size_bytes [1-9]' metrics.txt

step "backup while the hub runs"
docker compose exec -T hub /flagman-hub backup /backups/pilot.db
# created_at in hub_meta is set when a database is created: it tells this database from a
# fresh one. The backup is the hub's (mode 600): read it as root in a container.
created_at() {
  docker run --rm -v "$PWD/backups:/backups:ro" "$busybox" cat "/backups/$1" > "copy-$1"
  python3 - "copy-$1" <<'PY'
import sqlite3, sys
db = sqlite3.connect(sys.argv[1])
assert db.execute("PRAGMA integrity_check").fetchone()[0] == "ok"
version = db.execute("PRAGMA user_version").fetchone()[0]
tables = [r[0] for r in db.execute("SELECT name FROM sqlite_schema WHERE type = 'table'")]
assert version >= 1 and "users" in tables, (version, tables)
print(db.execute("SELECT value FROM hub_meta WHERE key = 'created_at'").fetchone()[0])
PY
}
original=$(created_at pilot.db)
echo "backup opens; database created at $original"

step "restore onto a new, empty volume"
docker compose down -v   # the volume goes; ./backups stays
sleep 1                  # created_at is in seconds: a new database must get another one
docker compose up -d --wait
logs=$(docker compose logs --no-color hub)
grep -q '"migrations_applied":[1-9]' <<<"$logs"  # a fresh database
docker compose exec -T hub /flagman-hub backup /backups/fresh.db
fresh=$(created_at fresh.db)
test "$fresh" != "$original"
docker compose stop hub
volume=$(docker volume ls -q --filter label=com.docker.compose.project=flagman --filter label=com.docker.compose.volume=hub-data)
docker run --rm -v "$volume:/data" -v "$PWD/backups:/backups:ro" "$busybox" \
  sh -c 'rm -f /data/hub.db-wal /data/hub.db-shm && cp /backups/pilot.db /data/hub.db && chown 65532:65532 /data/hub.db && chmod 600 /data/hub.db'
docker compose start hub
docker compose up -d --wait
test "$(https "$base/readyz")" = ok
logs=$(docker compose logs --no-color hub)
grep '"msg":"hub started"' <<<"$logs" | tail -n 1 | grep -q '"migrations_applied":0'
docker compose exec -T hub /flagman-hub backup /backups/restored.db
test "$(created_at restored.db)" = "$original"
echo "restored: the hub runs on the backup (created at $original), not on the fresh database"

step "all checks passed"
