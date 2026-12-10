# Install the hub as a binary with systemd

For a Linux server without containers: the hub's static binary as a systemd service, behind
your reverse proxy, with a nightly backup. The files are in
[`hub/deploy/systemd`](../../hub/deploy/systemd); they are also in the release's offline bundle,
under `deploy/systemd`. CI installs the hub this way on every change to it (`systemd units`
in [hub.yml](../../.github/workflows/hub.yml)).

You need systemd 247 or newer (Debian 11, Ubuntu 22.04, RHEL 9 and later) for
`LoadCredential`. An older systemd skips the settings it does not know, with a warning, and
the hub then finds no secret: remove `LoadCredential` and point
`FLAGMAN_HUB_OIDC_CLIENT_SECRET_FILE` at a file only the user `flagman-hub` can read. You
also need a reverse proxy that ends TLS (nginx, HAProxy, Apache), and what
[the compose guide](install.md#what-you-need) lists: a DNS name with a certificate, a client
in your IdP and a way out to the IdP.

## 1. The binary

Download the archive for your platform and check it as [Hub releases](releases.md) shows,
then:

```
tar -xzf flagman-hub_X.Y.Z_linux_amd64.tar.gz
sudo install -m 755 flagman-hub_X.Y.Z_linux_amd64/flagman-hub /usr/local/bin/flagman-hub
flagman-hub version
```

## 2. User and directories

```
sudo useradd --system --no-create-home --home-dir /var/lib/flagman-hub --shell /usr/sbin/nologin flagman-hub
sudo install -d -m 755 /etc/flagman-hub
sudo install -d -m 700 /etc/flagman-hub/credentials
sudo install -d -o flagman-hub -g flagman-hub -m 700 /var/backups/flagman-hub
```

systemd creates the data directory `/var/lib/flagman-hub` for the service, owned by that user
and closed to others.

## 3. Settings and the secret

```
sudo cp hub.env.example /etc/flagman-hub/hub.env
sudo chmod 640 /etc/flagman-hub/hub.env
sudoedit /etc/flagman-hub/hub.env
printf '%s' 'the-client-secret' | sudo tee /etc/flagman-hub/credentials/oidc-client-secret >/dev/null
sudo chmod 600 /etc/flagman-hub/credentials/oidc-client-secret
```

Fill in `hub.env` as in [the compose guide](install.md#4-settings-and-the-secret): the base
URL, the IdP's issuer and client id, the admin group. The secret stays readable by root only;
systemd hands it to the service in `/run/credentials/flagman-hub.service/`, where
`FLAGMAN_HUB_OIDC_CLIENT_SECRET_FILE` points.

The hub listens on `127.0.0.1:8080`. Point your reverse proxy there, and set
`FLAGMAN_HUB_REVERSE_PROXIES=127.0.0.1` so the hub takes the client's address from the
`X-Forwarded-For` the proxy appends. The proxy needs what the compose example's
[`nginx.conf`](../../hub/deploy/compose/nginx.conf) does: pass `X-Forwarded-For`, no buffering
and a long read timeout for event streams, bodies up to 2 MiB, and `/metrics` refused.

To let the hub end TLS itself instead, set `FLAGMAN_HUB_TLS_CERT_FILE` and
`FLAGMAN_HUB_TLS_KEY_FILE` (files the user `flagman-hub` can read, or pass them with more
`LoadCredential=` lines) and `FLAGMAN_HUB_ADDR=:8443`. Ports below 1024 need
`AmbientCapabilities=CAP_NET_BIND_SERVICE` in the unit, and the same in
`CapabilityBoundingSet=`.

## 4. The units

```
sudo install -m 644 flagman-hub.service flagman-hub-backup.service flagman-hub-backup.timer /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now flagman-hub.service flagman-hub-backup.timer
curl http://127.0.0.1:8080/readyz     # ok
```

`flagman-hub.service` runs the hub as `flagman-hub` with what it needs and nothing more: no
capabilities, a read-only system, no home directories, its own `/tmp`, only IPv4, IPv6 and
Unix sockets, and a system call filter. `systemd-analyze security flagman-hub` shows what is
closed. To change a setting of the unit, use `sudo systemctl edit flagman-hub` rather than
editing the file, so an upgrade of the file does not undo it.

`flagman-hub-backup.timer` backs the database up every night at 03:00 into
`/var/backups/flagman-hub` and removes backups older than 14 days. Take them off the server
with your backup system.

## Next

Sign in, connect `fm`, and from then on: [Operating the hub](operations.md), for logs,
backup, restore, upgrade and taking access away.
