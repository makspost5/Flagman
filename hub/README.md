# flagman-hub

The Flagman team hub (planned for 2.0.0, see [#54](https://github.com/makspost5/Flagman/issues/54)): a server your team runs inside its own
network so that everyone can open a task graph by link and see its progress. One static Go
binary holds the API, the web pages and the SQLite database.

This directory is a work in progress. Today the hub starts, creates its database and answers
health checks; the API and the pages come in the issues under #54. The API they will follow
is [the hub protocol](../docs/hub/protocol.md).

## Run

Binary (Go 1.26 or newer):

```
cd hub
go build -o flagman-hub ./cmd/flagman-hub
FLAGMAN_HUB_DATA_DIR=./data ./flagman-hub
```

Container:

```
docker build -t flagman-hub hub
docker run --read-only -p 8080:8080 -v flagman-hub-data:/data flagman-hub
```

The image is distroless, runs as user 65532 and writes only to the `/data` volume. A bind
mount must be writable by that user (`chown 65532:65532 <dir>`). The image sets no settings
in its environment, so a mounted config file is not overridden. The data directory is found
relative to the working directory `/`: if you change the working directory (`docker run -w`,
`workingDir` in Kubernetes), set `FLAGMAN_HUB_DATA_DIR=/data` as well.

Run one hub per database. Two hubs starting on the same volume (a rolling update) both come
up, but SQLite allows one writer at a time, so the hub does not scale by adding replicas.

## Commands

| Command | What it does |
|---|---|
| `flagman-hub` or `flagman-hub serve` | Run the hub. Stops cleanly on SIGTERM or Ctrl+C; a second signal stops it at once. |
| `flagman-hub healthcheck` | Ask the hub on this machine for `/healthz`; exit 0 if it answers. The image uses it as its `HEALTHCHECK`, since it has no shell or curl. |
| `flagman-hub version` | Print the version. |

## Configuration

Settings are environment variables. The same names can go in a file of `KEY=VALUE` lines
whose path is in `FLAGMAN_HUB_CONFIG`; environment variables win over the file. Blank lines
and lines starting with `#` are skipped; there are no comments after a value (a `#` there is
part of the value). An unknown name in the file is an error.

To read a setting from a file (Docker or Kubernetes secrets), set `NAME_FILE` to the file's
path instead of `NAME`. Setting both is an error.

| Setting | Default | Meaning |
|---|---|---|
| `FLAGMAN_HUB_ADDR` | `:8080` | Address to listen on. |
| `FLAGMAN_HUB_DATA_DIR` | `data`, relative to the working directory (`/data` in the image) | Directory with the database `hub.db`. The only place the hub writes to. |
| `FLAGMAN_HUB_BASE_URL` | empty | Public URL of the hub, for the links it will give out (not used yet). |
| `FLAGMAN_HUB_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`. |
| `FLAGMAN_HUB_TLS_CERT_FILE`, `FLAGMAN_HUB_TLS_KEY_FILE` | empty | Serve HTTPS with this certificate. Leave empty when TLS ends at a reverse proxy. |

## Endpoints

| Path | Meaning |
|---|---|
| `/healthz` | Liveness: the process serves HTTP. Does not touch the database. |
| `/readyz` | Readiness: the database answers. `503` otherwise. |
| `/version` | The hub version. |

## Logs

JSON lines on stdout, one per request: method, path, status, duration. Query strings and
request bodies are never logged; paths are cut at 256 bytes. Health checks are logged at
`debug` level. The start line gives the schema version and how many migrations were applied.

## Database

SQLite in WAL mode through a pure Go driver (no CGO). Schema migrations are built into the
binary and applied at start. A hub refuses to start on a database written by a newer hub;
run the newer version or restore a backup made for this one.

On Linux and macOS the database files are readable by the hub's user only: the hub creates
them with mode 0600, runs with umask 077, and sets files left by a restore or an older version
to 0600 when they have group or other bits or lack owner read and write. If it cannot change
a file's mode but can still write the file, it logs a warning and starts. On Windows the data
directory's access list applies; a read-only attribute on a database file is cleared.

On every system the hub refuses to start when it cannot write a database file, rather than
run on a read-only database.

## Releases

From 2.0.0 on, each release has signed binaries, a signed multi-arch image on
`ghcr.io/makspost5/flagman-hub`, CycloneDX SBOMs and an offline bundle for networks without
internet access. [Hub releases](../docs/hub/releases.md) lists the files and shows how to
verify them, with cosign or with openssl alone.

## Tests

```
cd hub
go test ./...
```
