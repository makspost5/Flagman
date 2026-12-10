#!/usr/bin/env bash
# Installs the hub with the systemd units of hub/deploy/systemd the way
# docs/hub/install-systemd.md tells to, and checks the service, its hardening, the nightly
# backup and a restore. Changes the machine: run it on a throwaway one (CI).
#
#   sudo FLAGMAN_HUB_BINARY=./flagman-hub hub/testdata/systemd-check.sh
set -euo pipefail

: "${FLAGMAN_HUB_BINARY:?set FLAGMAN_HUB_BINARY to the built binary}"
here=$(cd "$(dirname "$0")/.." && pwd)
units=$here/deploy/systemd
work=$(mktemp -d)
trap 'status=$?; if [ $status -ne 0 ]; then journalctl -u flagman-hub -u flagman-hub-backup --no-pager | tail -n 60; fi; rm -rf "$work"; exit $status' EXIT
step() { printf '\n== %s\n' "$*"; }

step "binary and user"
install -m 755 "$FLAGMAN_HUB_BINARY" /usr/local/bin/flagman-hub
flagman-hub version
useradd --system --no-create-home --home-dir /var/lib/flagman-hub --shell /usr/sbin/nologin flagman-hub

step "settings and the secret"
install -d -m 755 /etc/flagman-hub
install -d -m 700 /etc/flagman-hub/credentials
sed -e 's#https://flagman.example.com#http://127.0.0.1:8080#' "$units/hub.env.example" > /etc/flagman-hub/hub.env
chmod 640 /etc/flagman-hub/hub.env
printf '%s' 'not-a-real-secret' > /etc/flagman-hub/credentials/oidc-client-secret
chmod 600 /etc/flagman-hub/credentials/oidc-client-secret

step "units"
install -m 644 "$units"/flagman-hub.service "$units"/flagman-hub-backup.service \
  "$units"/flagman-hub-backup.timer /etc/systemd/system/
install -d -o flagman-hub -g flagman-hub -m 700 /var/backups/flagman-hub
systemctl daemon-reload
systemctl enable --now flagman-hub.service flagman-hub-backup.timer

step "the hub serves"
ready() { curl -fsS --retry 20 --retry-all-errors --retry-delay 1 http://127.0.0.1:8080/readyz; }
test "$(ready)" = ok
test "$(systemctl show -P User flagman-hub)" = flagman-hub
stat -c '%U %a' /var/lib/flagman-hub/hub.db | tee /dev/stderr | grep -qx 'flagman-hub 600'
curl -fsS http://127.0.0.1:8080/metrics | grep '^flagman_hub_database_size_bytes '
systemctl list-timers flagman-hub-backup.timer --no-pager | grep flagman-hub-backup
# the timer must not add a backup of its own while the check runs
systemctl stop flagman-hub-backup.timer
# how much the hardening closes; printed for the log, the unit fails to start if it is wrong
systemd-analyze security flagman-hub.service --no-pager | tail -n 1

step "the nightly backup, started now"
systemctl start flagman-hub-backup.service
backup=$(ls -t /var/backups/flagman-hub/hub-*.db | head -n 1)
echo "$backup"
stat -c '%U %a' "$backup" | grep -qx 'flagman-hub 600'
created_at() {
  python3 - "$1" <<'PY'
import sqlite3, sys
db = sqlite3.connect(f"file:{sys.argv[1]}?mode=ro", uri=True)
assert db.execute("PRAGMA integrity_check").fetchone()[0] == "ok"
print(db.execute("SELECT value FROM hub_meta WHERE key = 'created_at'").fetchone()[0])
PY
}
original=$(created_at "$backup")
echo "backup of the database created at $original"

step "lose the database, start on a fresh one"
systemctl stop flagman-hub
rm -f /var/lib/flagman-hub/hub.db /var/lib/flagman-hub/hub.db-wal /var/lib/flagman-hub/hub.db-shm
sleep 1   # created_at is in seconds
systemctl start flagman-hub
test "$(ready)" = ok
sudo -u flagman-hub FLAGMAN_HUB_DATA_DIR=/var/lib/flagman-hub flagman-hub backup /var/backups/flagman-hub/fresh.db
fresh=$(created_at /var/backups/flagman-hub/fresh.db)
test "$fresh" != "$original"

step "restore"
systemctl stop flagman-hub
sudo -u flagman-hub FLAGMAN_HUB_DATA_DIR=/var/lib/flagman-hub flagman-hub restore "$backup"
systemctl start flagman-hub
test "$(ready)" = ok
sudo -u flagman-hub FLAGMAN_HUB_DATA_DIR=/var/lib/flagman-hub flagman-hub backup /var/backups/flagman-hub/restored.db
test "$(created_at /var/backups/flagman-hub/restored.db)" = "$original"
echo "restored: the hub runs on the backup (created at $original)"

step "a restore under the running hub is refused"
if out=$(sudo -u flagman-hub FLAGMAN_HUB_DATA_DIR=/var/lib/flagman-hub flagman-hub restore "$backup" 2>&1); then
  echo "restore ran while the hub served"; exit 1
fi
echo "$out"
grep -q 'the hub is running' <<<"$out"

step "all checks passed"
