# Install the hub with Docker Compose

This guide runs the Flagman team hub for a pilot: one Linux server with Docker, the hub
behind nginx, sign-in through your identity provider (IdP). It takes about half an hour.
The files are in [`hub/deploy/compose`](../../hub/deploy/compose). CI runs this setup on
every change to the hub (`compose example` in [hub.yml](../../.github/workflows/hub.yml)).

What runs:

| Container | Image | Does |
|---|---|---|
| `hub` | `ghcr.io/makspost5/flagman-hub` | The hub: API, web pages, SQLite in the `hub-data` volume. No ports on the host. |
| `proxy` | `nginxinc/nginx-unprivileged` | Ends TLS with your certificate and passes requests to the hub. Ports 443 and 80. |

Both run with a read-only root filesystem, no Linux capabilities and as non-root users
(the hub as uid 65532, nginx as uid 101).

## What you need

- A Linux server with Docker Engine 24 or newer and Docker Compose 2.20 or newer.
- A DNS name for the hub, such as `flagman.example.com`, and a TLS certificate for it with
  its key, from your company's CA or any other.
- A client for the hub in your IdP: OpenID Connect, Authorization Code flow. Keycloak, ADFS,
  Entra ID, GitLab and Authentik all work. SAML and LDAP go through a broker such as
  Keycloak or Dex. A team without a company IdP can use Google:
  [Sign in with Google](#sign-in-with-google).
- Network: people reach the server on 443 (and 80, which only redirects). The hub needs one
  way out: to the IdP. See [Network](#network).

## 1. Get the files

Copy the directory `hub/deploy/compose` of the release you install, for example from the tag
`v2.2.0`:

```
git clone --depth 1 --branch v2.2.0 https://github.com/makspost5/Flagman.git flagman-src
cp -r flagman-src/hub/deploy/compose /opt/flagman
cd /opt/flagman
```

`compose.yaml` takes the image `ghcr.io/makspost5/flagman-hub:2.2`, the newest 2.2.x. To pin
one version, set `FLAGMAN_HUB_IMAGE=ghcr.io/makspost5/flagman-hub:2.2.0` in a `.env` file
next to `compose.yaml`. Without internet access on the server, load the image from the
offline bundle instead; [Hub releases](releases.md) shows how to verify it first.

## 2. Register the hub in your IdP

Create a confidential client:

- client id: `flagman-hub` (any name; it goes into `hub.env`);
- redirect URL: `https://flagman.example.com/auth/callback`;
- scopes: `openid profile email`;
- to give admin by group: send the person's groups in the `groups` claim of the ID token
  (Keycloak: a "Group Membership" mapper with the claim name `groups`).

The hub reads the IdP's metadata and keys when the first person signs in.
[Sign-in](../../hub/README.md#sign-in) in the hub's README has the details and the other
ways to sign in.

## 3. The certificate

Put the certificate with its chain and the key next to `compose.yaml`. nginx runs as uid
101 and must be able to read the key:

```
mkdir tls
cp /path/to/flagman.example.com.crt tls/hub.crt   # the certificate, then the intermediates
cp /path/to/flagman.example.com.key tls/hub.key
sudo chown 101:101 tls/hub.key && sudo chmod 400 tls/hub.key
```

When the certificate is renewed, replace the files and run `docker compose restart proxy`.

## 4. Settings and the secret

```
cp hub.env.example hub.env
```

Edit `hub.env`: the hub's address `FLAGMAN_HUB_BASE_URL`, the IdP's issuer URL and the
client id, the admin group. Every setting is in
[Configuration](../../hub/README.md#configuration).

The client secret goes into a file, readable by the hub's user only:

```
mkdir secrets
printf '%s' 'the-client-secret' > secrets/oidc-client-secret
sudo chown 65532:65532 secrets/oidc-client-secret && sudo chmod 400 secrets/oidc-client-secret
```

The directory for backups (see [Backup](#backup)) belongs to the hub's user too:

```
mkdir backups && sudo chown 65532:65532 backups && sudo chmod 700 backups
```

nginx listens on IPv4 and IPv6. On a server with IPv6 turned off in the kernel it does not
start: remove the two `listen [::]:...` lines from `nginx.conf`.

The compose network is `172.30.80.0/24`, with nginx at `172.30.80.10`. If that range is
used in your network, change the subnet and both addresses in `compose.yaml`; the hub's
`FLAGMAN_HUB_REVERSE_PROXIES` must stay the address of nginx.

## 5. Start

```
docker compose up -d --wait
curl https://flagman.example.com/readyz     # ok
```

Open `https://flagman.example.com/signin` and sign in. A member of the admin group signs in
with the `admin` role. Then sign `fm` in from a computer of the team:

```
fm hub login https://flagman.example.com
```

`docker compose logs hub` shows the hub's log: JSON lines, one per request, and audit lines
with `"msg":"audit"`. The audit also goes to a table in the database, which the hub never
trims; see [Audit](../../hub/README.md#audit). The log never has tokens, codes, passwords
or the text of notes.

## Network

**In:** people and `fm` reach nginx on 443. Port 80 only redirects to 443. The hub publishes
no ports; nginx reaches it inside the compose network.

**Out:** the hub opens connections to one place: the IdP, at the issuer URL and at the
endpoints its metadata names (token endpoint and keys). There is no telemetry, no update
check, no fonts or scripts from other sites. The `no outbound connections` job in CI runs
the hub's tests, a sign-in through Keycloak among them, with every other connection dropped
and fails if the hub tries one. Your firewall can allow the hub's container the IdP alone.

If the IdP is reached through the company's HTTP proxy, set `HTTPS_PROXY` (and `NO_PROXY`)
in `hub.env`. If the IdP's certificate is issued by your company's CA, give the hub that CA:
put it in a directory `ca/` as a PEM file and create `compose.override.yaml` next to
`compose.yaml` (Compose merges it in):

```yaml
services:
  hub:
    environment:
      SSL_CERT_DIR: /etc/flagman/ca
    volumes:
      - ./ca:/etc/flagman/ca:ro
```

The hub then trusts the CAs of its image and the ones in that directory.

## Metrics

The hub serves Prometheus metrics at `/metrics` on its own port, without sign-in. nginx
answers `404` for it, so it stays inside the compose network. To scrape it, attach
Prometheus to the network `flagman_flagman` and add:

```yaml
scrape_configs:
  - job_name: flagman-hub
    static_configs:
      - targets: ["hub:8080"]
```

| Metric | Type | Meaning |
|---|---|---|
| `flagman_hub_http_requests_total{route, code}` | counter | Answered requests by route (such as `GET /api/v1/graphs/{id}`) and status code. Requests answered before a route took them (a method not allowed, a cross-site write refused, the database unreadable at sign-in) are `route="none"`. |
| `flagman_hub_http_request_duration_seconds{route}` | histogram | Time to answer, by route. |
| `flagman_hub_event_streams` | gauge | Open event streams of `fm` and web pages. |
| `flagman_hub_database_size_bytes` | gauge | The database on disk, with its write-ahead log. |
| `flagman_hub_build_info{version}` | gauge | Always 1; the version is in the label. |
| `flagman_hub_start_time_seconds`, `flagman_hub_uptime_seconds` | gauge | When the hub started, and for how long it has run. |

Useful queries:

```
# share of requests that failed on the hub's side
sum(rate(flagman_hub_http_requests_total{code=~"5.."}[5m])) / sum(rate(flagman_hub_http_requests_total[5m]))
# 95th percentile of answer time, without the event streams that stay open
histogram_quantile(0.95, sum by (le) (rate(flagman_hub_http_request_duration_seconds_bucket{route!~".*/stream"}[5m])))
```

## Backup

`flagman-hub backup` copies the database while the hub serves. It writes the copy under a
temporary name, checks it with SQLite's `integrity_check` and only then renames it, so a
file with the final name is always a whole backup. It never overwrites a file.

```
docker compose exec hub /flagman-hub backup /backups/hub-$(date -u +%Y%m%d-%H%M%S).db
```

The file lands in `backups/` next to `compose.yaml`, with mode 600. Take it to your backup
storage from there, and remove old ones. A cron line for every night at 03:00:

```
0 3 * * * cd /opt/flagman && docker compose exec -T hub /flagman-hub backup /backups/hub-$(date -u +\%Y\%m\%d).db
```

A backup holds everything the hub knows: graphs, notes, who signed in, the hashes of tokens
(never the tokens), and the [audit log](../../hub/README.md#audit), which keeps the text of
every hidden entry and is never trimmed by the hub. So a secret someone pasted into the
journal and an admin hid is still in every later backup. Keep backups as you keep the server,
and decide how long to keep them by your data-protection rules.

Without a path, `flagman-hub backup` writes to `backups/` in the data directory
(`/data/backups` in the image), which is inside the volume.

## Restore

Stop the hub, restore, start it:

```
docker compose stop hub
docker compose run --rm --no-deps hub restore /backups/hub-20261210.db
docker compose start hub
```

`flagman-hub restore` checks the backup first and refuses while the hub runs. It keeps the
database it replaces next to it as `hub.db.before-restore-<time>`; remove that once the
restored hub works. A restore takes the hub back in time for everyone, and the machines with
`fm` need a step too: see [What a restore takes back](operations.md#what-a-restore-takes-back).

## Upgrade

Make a backup, then take the new image and restart. If you pinned a version in `.env`,
change `FLAGMAN_HUB_IMAGE` there first.

```
docker compose exec hub /flagman-hub backup /backups/before-upgrade-$(date -u +%Y%m%d-%H%M%S).db
docker compose pull hub && docker compose up -d --wait
```

The hub applies its schema migrations at start; the start line of the log says how many.
There is no way back to an older hub on a migrated database: to go back, run the older
image on the backup made before the upgrade.

## Sign in with Google

A team without a company IdP can sign in with Google accounts, personal Gmail or Google
Workspace. Anyone can make a Google account, so the hub then needs the list of the people who
may sign in; without it the hub does not start.

In the Google Cloud Console, under "APIs & Services", "Credentials", create an OAuth client
ID of type "Web application" with the authorized redirect URI
`https://flagman.example.com/auth/callback` (your `FLAGMAN_HUB_BASE_URL` and
`/auth/callback`). Google needs an `https` base URL here. The consent screen needs only the
scopes `openid`, `email` and `profile`. Put the client secret into
`secrets/oidc-client-secret` as in [step 4](#4-settings-and-the-secret), and set in `hub.env`:

```
FLAGMAN_HUB_OIDC_ISSUER=https://accounts.google.com
FLAGMAN_HUB_OIDC_CLIENT_ID=1234567890-abc.apps.googleusercontent.com
FLAGMAN_HUB_OIDC_SCOPES=openid email profile
FLAGMAN_HUB_ALLOWED_EMAILS=alice@example.com,bob@example.com   # your team's addresses
FLAGMAN_HUB_ADMINS=alice@example.com
```

With Google Workspace, `FLAGMAN_HUB_ALLOWED_DOMAINS=example.com` lets in every account of
that Workspace domain instead: the hub compares it with the `hd` claim, so a personal Google
account made with an `@example.com` address does not get in. A team on personal Gmail
accounts uses `FLAGMAN_HUB_ALLOWED_EMAILS`. Google sends no groups claim, so give admin by e-mail in
`FLAGMAN_HUB_ADMINS`; leave `FLAGMAN_HUB_ADMIN_GROUPS` empty. Google marks the e-mails of its
accounts verified, which the hub requires. A person not on the list sees a page that says
they are not allowed. The `hd` check works only when the hub signs in with Google itself, as
here; behind `oauth2-proxy` a domain entry matches the domain of the e-mail, so restrict the
domain in `oauth2-proxy` or use `FLAGMAN_HUB_ALLOWED_EMAILS`.
To add or remove someone, change the list and restart the hub; a
removed person's sessions and `fm` sign-ins end at that start.

## Sign-in through oauth2-proxy instead

If your company signs people in to internal services through `oauth2-proxy`, the hub can
take the person from its headers instead of talking OIDC itself (see "Trusted header" in
[Sign-in](../../hub/README.md#sign-in)). Run oauth2-proxy as a third service and set in
`hub.env`:

```
FLAGMAN_HUB_TRUSTED_PROXIES=172.30.80.30      # the address of oauth2-proxy, nothing else
```

and leave the `FLAGMAN_HUB_OIDC_*` settings out. Web pages then go through oauth2-proxy, but
`fm` cannot pass its sign-in page: send `fm`'s requests from nginx to the hub directly.
These are requests with an `Authorization: Bearer` header, and the endpoints of `fm`'s own
sign-in:

```nginx
upstream flagman_hub    { server hub:8080; }
upstream flagman_signin { server oauth2-proxy:4180; }

map $http_authorization $flagman_upstream {
    "~*^bearer\s"  flagman_hub;
    default        flagman_signin;
}

server {
    # ... listen, TLS and /metrics as in nginx.conf
    location ~ ^/api/v1/(info|device/code|token|token/revoke)$ {
        proxy_pass http://flagman_hub;
        # the proxy_set_header and proxy_buffering lines of nginx.conf
    }
    location / {
        proxy_pass http://$flagman_upstream;
        # the proxy_set_header and proxy_buffering lines of nginx.conf
    }
}
```

The hub takes people from headers only when the TCP peer is oauth2-proxy: requests nginx
sends straight to the hub come from nginx's address, and a request with a bearer token is
decided by the token alone. That holds only if oauth2-proxy sets or removes
`X-Forwarded-User`, `X-Forwarded-Preferred-Username`, `X-Forwarded-Email` and
`X-Forwarded-Groups` on every request it passes on, so a client cannot bring its own: keep
`--pass-user-headers` on, and do not turn off `--skip-auth-strip-headers` if you use skip-auth
routes. CI runs the OIDC setup above, not this one.
