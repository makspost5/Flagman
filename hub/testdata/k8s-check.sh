#!/usr/bin/env bash
# Runs the Kubernetes example (hub/deploy/k8s) in a kind cluster the way
# docs/hub/install-kubernetes.md and docs/hub/operations.md tell to: secrets, the manifest,
# the hub ready, metrics on their own port only, a backup through kubectl exec, a restore
# through the restore Job.
#
#   FLAGMAN_HUB_IMAGE=flagman-hub:ci hub/testdata/k8s-check.sh
#
# Needs docker, kind, kubectl, openssl, curl and python3. Creates and deletes the kind
# cluster "flagman-check".
set -euo pipefail

: "${FLAGMAN_HUB_IMAGE:?set FLAGMAN_HUB_IMAGE to a local image of the hub}"
here=$(cd "$(dirname "$0")/.." && pwd)
k8s=$here/deploy/k8s
work=$(mktemp -d)
cluster=flagman-check
k() { kubectl --context "kind-$cluster" -n flagman "$@"; }
cleanup() {
  status=$?
  if [ $status -ne 0 ]; then
    k get all,pvc,events 2>&1 | tail -n 40 || true
    k logs deploy/flagman-hub --tail 40 2>&1 || true
  fi
  kill "${pf:-}" 2>/dev/null || true
  kind delete cluster --name "$cluster" >/dev/null 2>&1 || true
  rm -rf "$work"
  exit $status
}
trap cleanup EXIT
step() { printf '\n== %s\n' "$*"; }
cd "$work"

step "cluster"
kind create cluster --name "$cluster" --wait 120s
kind load docker-image "$FLAGMAN_HUB_IMAGE" --name "$cluster"
kubectl --context "kind-$cluster" create namespace flagman

step "secrets, as the guide makes them"
sed -e 's#https://flagman.example.com#https://flagman.test#' \
    -e '/^FLAGMAN_HUB_OIDC_CLIENT_SECRET_FILE=/d' "$k8s/hub.env.example" > hub.env
printf '%s' 'not-a-real-secret' > oidc-client-secret
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 1 \
  -subj /CN=flagman.test -keyout hub.key -out hub.crt 2>/dev/null
k create secret generic flagman-hub-env --from-env-file=hub.env
k create secret generic flagman-hub-oidc --from-file=client-secret=oidc-client-secret
k create secret tls flagman-hub-tls --cert=hub.crt --key=hub.key

step "apply"
# the published image is not there yet: use the local one
# kind's pod network is 10.244.0.0/16
sed -e "s#image: ghcr.io/makspost5/flagman-hub:[0-9.]*\$#image: $FLAGMAN_HUB_IMAGE#" \
    -e "s#SET-THE-INGRESS-CONTROLLER-POD-RANGE#10.244.0.0/16#" "$k8s/flagman-hub.yaml" > hub.yaml
grep -q 'REVERSE_PROXIES, value: "10.244.0.0/16"' hub.yaml
k apply -f hub.yaml
k apply --dry-run=server -f "$k8s/network-policy.yaml"   # valid; not enforced here
k rollout status deploy/flagman-hub --timeout 180s

forward() {
  kill "${pf:-}" 2>/dev/null || true
  k port-forward svc/flagman-hub 18080:8080 19090:9090 >/dev/null 2>&1 &
  pf=$!
  for i in $(seq 30); do curl -fsS http://127.0.0.1:18080/readyz >/dev/null 2>&1 && return 0; sleep 1; done
  return 1
}
forward

step "the hub serves; metrics only on their port"
test "$(curl -fsS http://127.0.0.1:18080/readyz)" = ok
test "$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:18080/metrics)" = 404
curl -fsS http://127.0.0.1:19090/metrics | grep '^flagman_hub_database_size_bytes '
user=$(k get pod -l app.kubernetes.io/name=flagman-hub -o jsonpath='{.items[0].spec.securityContext.runAsUser}')
test "$user" = 65532

created_at() {
  python3 - "$1" <<'PY'
import sqlite3, sys
db = sqlite3.connect(f"file:{sys.argv[1]}?mode=ro", uri=True)
assert db.execute("PRAGMA integrity_check").fetchone()[0] == "ok"
print(db.execute("SELECT value FROM hub_meta WHERE key = 'created_at'").fetchone()[0])
PY
}

step "backup through kubectl exec"
k exec deploy/flagman-hub -- /flagman-hub backup - > backup.db
original=$(created_at backup.db)
echo "backup of the database created at $original"

maintenance() {
  k apply -f "$k8s/maintenance-pod.yaml"
  k wait --for=condition=Ready pod/flagman-hub-maintenance --timeout 120s
}
done_maintenance() { k delete pod flagman-hub-maintenance --wait; }
hub_up() {
  k scale deploy/flagman-hub --replicas 1
  k rollout status deploy/flagman-hub --timeout 180s
  forward
}

step "lose the database, start on a fresh one"
k scale deploy/flagman-hub --replicas 0
k wait --for=delete pod -l app.kubernetes.io/name=flagman-hub --timeout 120s
maintenance
k exec flagman-hub-maintenance -- rm -f /data/hub.db /data/hub.db-wal /data/hub.db-shm
done_maintenance
sleep 1   # created_at is in seconds
hub_up
k exec deploy/flagman-hub -- /flagman-hub backup - > fresh.db
test "$(created_at fresh.db)" != "$original"

step "restore, as operations.md tells"
k scale deploy/flagman-hub --replicas 0
k wait --for=delete pod -l app.kubernetes.io/name=flagman-hub --timeout 120s
sed -e "s#image: ghcr.io/makspost5/flagman-hub:[0-9.]*\$#image: $FLAGMAN_HUB_IMAGE#" "$k8s/restore-job.yaml" > restore-job.yaml
k apply -f restore-job.yaml
pod=
for i in $(seq 60); do
  pod=$(k get pod -l job-name=flagman-hub-restore -o name 2>/dev/null)
  [ -n "$pod" ] && k exec "$pod" -c upload -- true 2>/dev/null && break
  sleep 2
done
test -n "$pod"
k exec "$pod" -c upload -- rm -f /data/restore.ready
k cp backup.db "${pod#pod/}:/data/restore.db" -c upload
k exec "$pod" -c upload -- touch /data/restore.ready
k wait --for=condition=Complete job/flagman-hub-restore --timeout 300s
log=$(k logs job/flagman-hub-restore -c restore)
echo "$log"
grep -q 'the database it replaced is kept as /data/hub.db.before-restore-' <<<"$log"
k delete job flagman-hub-restore --wait
hub_up
k exec deploy/flagman-hub -- /flagman-hub backup - > restored.db
test "$(created_at restored.db)" = "$original"
echo "restored: the hub runs on the backup (created at $original)"

step "all checks passed"
