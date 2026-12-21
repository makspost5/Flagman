# Operating the hub

Day-to-day work with a running hub: health, logs, metrics, backup, restore, upgrade and
taking access away. It applies to every way of installing it:

- [Docker Compose](install.md), the pilot setup;
- [binary and systemd](install-systemd.md);
- [Kubernetes](install-kubernetes.md).

What the hub stores and what it exposes is in [Security of the hub](security.md).

## Where things are

| | Compose | systemd | Kubernetes |
|---|---|---|---|
| Database | volume `flagman_hub-data`, `/data/hub.db` in the container | `/var/lib/flagman-hub/hub.db` | PVC `flagman-hub-data`, `/data/hub.db` in the pod |
| Settings | `hub.env` next to `compose.yaml` | `/etc/flagman-hub/hub.env` | secret `flagman-hub-env` |
| Secrets | `secrets/` | `/etc/flagman-hub/credentials/` | secret `flagman-hub-oidc` |
| Log | `docker compose logs hub` | `journalctl -u flagman-hub` | `kubectl logs deploy/flagman-hub` |
| Backups | `backups/` | `/var/backups/flagman-hub` | wherever you keep them |

The hub writes only to its data directory. It keeps nothing else on disk: no cache, no
temporary files.

## Health

- `/healthz`: the process serves HTTP. It never touches the database, so a slow disk does not
  get the hub restarted. Use it for liveness.
- `/readyz`: the database answers. `503` otherwise. Use it for readiness and for your
  monitoring.
- `flagman-hub healthcheck` asks `/healthz` of the hub on the same machine. The image uses it,
  since it has no curl.

## Logs and audit

The hub writes JSON lines to stdout: one per request (method, path, status, time), and audit
lines with `"msg":"audit"`. Health checks and scrapes of `/metrics` are logged at `debug`
level. The log never has tokens, codes, passwords, cookies, query strings, request bodies or
the text of notes.

Audit records also go to the `audit` table of the database, and the hub never removes them.
The list of recorded actions is in [Audit](../../hub/README.md#audit). Until the hub has a page
for it, an admin of the server reads the table with `sqlite3` on a backup:

```
sqlite3 -readonly hub-20261210.db "SELECT at, event, user_id, graph_id, details FROM audit ORDER BY at DESC LIMIT 50"
```

## Metrics

`/metrics` in the Prometheus text format; the metrics and useful queries are in
[Metrics](install.md#metrics). It needs no sign-in, so keep it inside your network:

- behind a reverse proxy, refuse `/metrics` there (the compose example does);
- or set `FLAGMAN_HUB_METRICS_ADDR`, for example `:9090`: the hub then serves `/metrics` only
  on that address and answers `404` for it on its own port. The Kubernetes example does this.

## Backup

`flagman-hub backup` copies the database while the hub serves. The copy is checked with
SQLite's `integrity_check`, written under a temporary name and only then given its own, so a
file with the final name is always a whole backup. It never overwrites a file.

| Command | Where the copy goes |
|---|---|
| `flagman-hub backup FILE` | to `FILE` |
| `flagman-hub backup DIR` | into the existing directory `DIR`, as `hub-<UTC time>.db` |
| `flagman-hub backup` | into `backups/` in the data directory |
| `flagman-hub backup -` | to stdout, for `kubectl exec`; the message goes to stderr |

Run it as the hub's user, with `FLAGMAN_HUB_DATA_DIR` set as for the hub:

- **Compose:** `docker compose exec hub /flagman-hub backup /backups`
- **systemd:** the timer `flagman-hub-backup.timer` runs it every night at 03:00 into
  `/var/backups/flagman-hub` and removes backups older than 14 days. By hand:
  `sudo systemctl start flagman-hub-backup`.
- **Kubernetes:** the copy comes through `kubectl exec`. Keep it closed to others, and give it
  its name only once it is whole:

  ```
  f=hub-$(date -u +%Y%m%d-%H%M%S).db
  (umask 077; kubectl -n flagman exec deploy/flagman-hub -- /flagman-hub backup - > "$f.partial") && mv "$f.partial" "$f"
  ```

A backup is a plain SQLite file, mode 600. It holds everything the hub knows: graphs,
snapshots, the journal, who signed in, the hashes of tokens (never the tokens) and the audit
log, which keeps the text of every hidden entry. Keep backups as you keep the server, and
decide how long by your data-protection rules. Take them off the server: a backup on the same
disk does not survive the disk.

## Restore

The hub must be stopped. `flagman-hub restore FILE` checks the backup (integrity, that it is
a hub database, a schema this hub knows), puts it in place of the database and keeps the
database it replaced as `hub.db.before-restore-<UTC time>` next to it. Remove that file once
the restored hub works. While the hub runs, or after it crashed, the database has
`hub.db-wal` and `hub.db-shm` next to it, and `restore` refuses; start and stop a crashed hub
once, then restore.

**Compose:**

```
docker compose stop hub
docker compose run --rm --no-deps hub restore /backups/hub-20261210.db
docker compose start hub
```

**systemd:**

```
sudo systemctl stop flagman-hub
sudo -u flagman-hub FLAGMAN_HUB_DATA_DIR=/var/lib/flagman-hub flagman-hub restore /var/backups/flagman-hub/hub-20261210-030512.db
sudo systemctl start flagman-hub
```

The backup must be readable by the user `flagman-hub`.

**Kubernetes:** the image has no shell and no tar, so the restore runs as a Job
([`restore-job.yaml`](../../hub/deploy/k8s/restore-job.yaml); set its image to the one of
your Deployment). Its first container waits for the backup; then the hub's image restores
it. The volume is ReadWriteOnce: stop the hub first.

```
kubectl -n flagman scale deploy/flagman-hub --replicas 0
kubectl -n flagman wait --for=delete pod -l app.kubernetes.io/name=flagman-hub
kubectl -n flagman apply -f restore-job.yaml
until pod=$(kubectl -n flagman get pod -l job-name=flagman-hub-restore -o name) && [ -n "$pod" ] &&
  kubectl -n flagman exec "$pod" -c upload -- true 2>/dev/null; do sleep 2; done
kubectl -n flagman exec "$pod" -c upload -- rm -f /data/restore.ready
kubectl -n flagman cp hub-20261210.db "${pod#pod/}:/data/restore.db" -c upload
kubectl -n flagman exec "$pod" -c upload -- touch /data/restore.ready
kubectl -n flagman wait --for=condition=Complete job/flagman-hub-restore --timeout=30m
kubectl -n flagman logs job/flagman-hub-restore -c restore
kubectl -n flagman delete job flagman-hub-restore
kubectl -n flagman scale deploy/flagman-hub --replicas 1
```

If the Job fails, or the wait times out, read its log (`kubectl -n flagman logs
job/flagman-hub-restore -c restore`): it says why, and on a failure the database is as it
was. Delete the Job before you try again; applying a Job that already ran starts nothing. Once the restored hub
works, remove `/data/restore.db` and `/data/hub.db.before-restore-*` with the maintenance pod
([`maintenance-pod.yaml`](../../hub/deploy/k8s/maintenance-pod.yaml), with the hub scaled to
0 again). The busybox image of both comes from Docker Hub: in a cluster without access to
it, mirror it into your registry and name it there.

A backup made by an older hub is migrated when the hub starts. `restore` refuses a backup
made by a newer hub: run that version on it. CI restores a backup this way on every change to the
hub, for each of the three setups.

### What a restore takes back

A restore takes the hub back to the moment of the backup, for everyone:

- Entries hidden since the backup are visible again: hide them again.
- Sign-ins revoked since the backup work again, until they expire: a web session for up to
  12 hours after its sign-in, `fm`'s for up to 90 days. Revoke them again on `/tokens` (an
  admin's **Revoke all** for a person who left). The allowlist and the admin settings are
  read again at the start, so a person the list keeps out has their sign-ins ended then.
- Graphs handed over or archived since the backup are back with their previous owner and
  state: hand them over or archive them again.
- Snapshots and entries written since then are gone from the hub.
- `fm` sign-ins that refreshed since the backup hold a refresh token the restored database does
  not know (the hub replaces it on every refresh): those people run `fm hub login` again. On
  the local hub, `fm hub restore` signs `fm` in again itself.
- The machine that publishes a graph stops sending it, with "the hub holds another version
  of this graph". Every machine with the graph keeps the journal entries it pulled, the
  removed ones too, and never pulls the entries the hub writes under numbers it already had.
  On each of them, delete `cursor.json` and `inbox.jsonl` in `~/.flagman/state/<graph id>/`
  (the id is the last part of the graph's link, `/g/<graph id>`; leave the other files, they
  hold notes not sent yet and what sessions were already told). On the machine that
  publishes, then run `fm hub publish TASK`, which reports the conflict, and
  `fm hub publish TASK --overwrite` (or `fm hub pull TASK --overwrite` to keep what the hub
  has now).

### Moving the hub to another server

Install the hub on the new server, stop the old one, make a last backup there, restore it on
the new one and move the DNS name. `fm` keeps working: its tokens are in the database.

## Upgrade

Read the [changelog](../../CHANGELOG.md) of the new version, make a backup, then:

- **Compose:** change `FLAGMAN_HUB_IMAGE` in `.env` if you pinned a version, then
  `docker compose pull hub && docker compose up -d --wait`.
- **systemd:** verify the new binary ([Hub releases](releases.md)), replace
  `/usr/local/bin/flagman-hub`, `sudo systemctl restart flagman-hub`.
- **Kubernetes:** set the new image, `kubectl -n flagman set image deploy/flagman-hub hub=ghcr.io/makspost5/flagman-hub:X.Y.Z`.
  The Deployment replaces the pod by stopping the old one first.

The hub applies its schema migrations at start; the start line of the log says how many. A
migrated database does not go back: to return to the older version, run it on the backup
made before the upgrade.

Update the hub before the team updates the plugin. A plugin newer than the hub keeps working,
but a graph with an item linked to a hub graph (a subgraph) stops syncing: `fm show` says the
hub is older than the plugin. It syncs again by itself once the hub is updated; a graph whose first publish the old hub
refused needs `fm hub publish` again after the update.

## Taking access away

- **A person leaves.** Remove them from the IdP or its group, or from the allowlist: they
  cannot sign in again, and an admin role ends at their next sign-in. What they already hold
  stays valid until it expires: a web session for up to 12 hours, and `fm`'s sign-in for up
  to 90 days. So an admin also opens `/tokens` and presses **Revoke all** next to that
  person: it ends their web sessions, `fm`'s sign-ins and device codes `fm` has not
  collected, at once. A graph page they already have open stops its live updates within a
  minute. A sign-in through the trusted proxy has no session on the hub: end it at the proxy
  or the IdP, and its live updates stop within 10 minutes.

  What ends what, by sign-in method:

  | Sign-in | Ends by itself | An admin ends it | Open live updates stop |
  |---|---|---|---|
  | Web, through OIDC | 12 hours after sign-in | **Revoke all** on `/tokens`; the allowlist at the next start | within a minute |
  | Web, through the trusted proxy | when the proxy's own session ends | at the proxy or the IdP; the hub keeps no session for it | within 10 minutes |
  | Emergency admin | 12 hours after sign-in, and at every start of the hub | unset the password and restart | within a minute |
  | `fm` | 90 days after sign-in, or 30 days without use | **Revoke all** on `/tokens`; the person revokes one computer there | within a minute |

  A group change in the IdP takes a role away at the next sign-in, not before: revoke the
  person's sign-ins if it must end now.
- **A computer is lost.** The person, or an admin, revokes that computer's sign-in on
  `/tokens`. On a computer that is still there, `fm hub logout` does the same.
- **The emergency admin.** Unset `FLAGMAN_HUB_EMERGENCY_PASSWORD` once sign-in through SSO
  works. Every start of the hub ends the emergency admin's sessions.
- **The OIDC client secret leaked.** Make a new secret in the IdP, put it in the hub's secret
  file, restart the hub. Nobody signs in again: sessions and tokens are the hub's own.

Revoked sign-ins and approvals are in the audit log.
