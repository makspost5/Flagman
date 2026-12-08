# flagman-hub

The Flagman team hub (planned for 2.0.0, see [#54](https://github.com/makspost5/Flagman/issues/54)): a server your team runs inside its own
network so that everyone can open a task graph by link and see its progress. One static Go
binary holds the API, the web pages and the SQLite database.

This directory is a work in progress. Today the hub starts, creates its database and answers
health checks; the API and the pages come in the issues under #54.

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
mount must be writable by that user (`chown 65532:65532 <dir>`).

## Commands

| Command | What it does |
|---|---|
| `flagman-hub` or `flagman-hub serve` | Run the hub. Stops cleanly on SIGTERM or Ctrl+C. |
| `flagman-hub healthcheck` | Ask the hub on this machine for `/healthz`; exit 0 if it answers. The image uses it as its `HEALTHCHECK`, since it has no shell or curl. |
| `flagman-hub version` | Print the version. |

## Configuration

Settings are environment variables. The same names can go in a file of `KEY=VALUE` lines
(blank lines and `#` comments allowed) whose path is in `FLAGMAN_HUB_CONFIG`; environment
variables win over the file. An unknown name in the file is an error.

To read a setting from a file (Docker or Kubernetes secrets), set `NAME_FILE` to the file's
path instead of `NAME`. Setting both is an error.

| Setting | Default | Meaning |
|---|---|---|
| `FLAGMAN_HUB_ADDR` | `:8080` | Address to listen on. |
| `FLAGMAN_HUB_DATA_DIR` | `data` (`/data` in the image) | Directory with the database `hub.db`. The only place the hub writes to. |
| `FLAGMAN_HUB_BASE_URL` | derived from requests | Public URL of the hub, used in links. |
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
request bodies are never logged. Health checks are logged at `debug` level.

## Database

SQLite in WAL mode through a pure Go driver (no CGO). Schema migrations are built into the
binary and applied at start. A hub refuses to start on a database written by a newer hub;
run the newer version or restore a backup made for this one.

## Tests

```
cd hub
go test ./...
```
