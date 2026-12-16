# pixelpace-tools

Runs [PixelPace](https://pixelpace.app) as a whole. There is no application code here. The pages are in [pixelpace-web](https://github.com/softsrv/pixelpace-web), and the JSON API and its migrations are in [pixelpace-api](https://github.com/softsrv/pixelpace-api). This repository holds the two compose stacks and the configuration for Postgres, Valkey and backups.

| File | What it's for |
|---|---|
| `compose.development.yaml` + `.env.development` | Local development: builds web and API from checkouts next to this one, with live reload, and runs smtp4dev for mail |
| `compose.production.yaml` + `.env.production` | A server: runs the published images behind Caddy (HTTPS), with migrations, backups and log shipping |

Always run `docker compose`, the Docker CLI plugin, not the old standalone `docker-compose`. You need **Compose 2.24 or newer** (`env_file` with `required:` and inline `configs: content:`) and buildx 0.17 or newer for the development builds. Check with `docker compose version`.

## Development

Check out the three repositories side by side:

```
pixelpace-app/
  pixelpace-api/
  pixelpace-web/
  pixelpace-tools/   ← run compose from here
```

```sh
docker compose -f compose.development.yaml up --build     # add -d to run in the background
docker compose -f compose.development.yaml logs -f api web
docker compose -f compose.development.yaml down           # add -v to wipe the dev database
```

| Service | Where | Notes |
|---|---|---|
| web | http://localhost:8080 | air on `../pixelpace-web`: saving a Go file, template, CSS or JS rebuilds Tailwind and the binary, then restarts it |
| api | http://localhost:8081 | air on `../pixelpace-api`: saving a `.go` or `.sql` file rebuilds and restarts it |
| smtp4dev | http://localhost:5000 (SMTP on 2525) | Catches every email the API sends, such as verification links |
| postgres | localhost:5432 (`pixelpace`/`pixelpace`) | For psql or a GUI; data persists in the `pixelpace-dev_pgdata` volume |
| valkey | localhost:6379 | |
| migrate | | Runs the API checkout's `api migrate up` (`go run`) on every `up`, before the API starts |

Every port is bound to 127.0.0.1. Settings come from `.env.development`, which is committed and holds development-only values. To change something just for yourself, such as Concept2 credentials, put it in `.env.development.local` (gitignored). Values there override `.env.development`.

Run a pending migration by hand, or roll one back:

```sh
docker compose -f compose.development.yaml run --rm migrate                                       # up
docker compose -f compose.development.yaml run --rm migrate go run ./cmd/api migrate down 1       # roll back one
docker compose -f compose.development.yaml run --rm migrate go run ./cmd/api migrate version
```

## Production

A server needs only two files in one directory: `compose.production.yaml` and `.env.production`. Everything else is an image, and the configuration for Caddy, Postgres, Valkey and Fluent Bit is inline in the compose file.

```sh
curl -fsSLO https://raw.githubusercontent.com/softsrv/pixelpace-tools/main/compose.production.yaml
curl -fsSL -o .env.production https://raw.githubusercontent.com/softsrv/pixelpace-tools/main/.env.production.example
$EDITOR .env.production        # URLs, secrets, SMTP, syslog server, backups
docker compose -f compose.production.yaml up -d
```

Point the DNS for `WEB_BASE_URL` and `API_BASE_URL` (e.g. `pixelpace.app` and `api.pixelpace.app`) at the server first, because Caddy fetches the certificates on the first start.

| Service | Image | What it does |
|---|---|---|
| caddy | `caddy:2.11-alpine` | HTTPS for both sites. It publishes the only public ports (80 and 443, plus 443/udp for HTTP/3) |
| web | `trriplejay/pixelpace-web` | Page shells. It serves them whether or not the API is up |
| api | `trriplejay/pixelpace-api` | The API. It starts only after migrate succeeds |
| migrate | `trriplejay/pixelpace-api` | The API image's `migrate up`: applies pending migrations on every `up`, then exits. The migrations are built into the image, so they always match the API version |
| postgres | `postgres:17-alpine` | The database, in the `pixelpace_pgdata` volume |
| valkey | `valkey/valkey:9-alpine` | Live race fan-out (pub/sub only) |
| backup | `trriplejay/pixelpace-backup` | A pg_dump each day at `BACKUP_TIME` into `./backups`, copied to S3-compatible storage when `BACKUP_S3_BUCKET` is set |
| logs | `fluent/fluent-bit:5.2` | Receives every other container's output and forwards it over UDP (RFC 5424) to `PIXELPACE_SYSLOG_HOST:PIXELPACE_SYSLOG_PORT` |

Day to day:

```sh
docker compose -f compose.production.yaml pull && docker compose -f compose.production.yaml up -d   # update to the newest images (migrations run first)
docker compose -f compose.production.yaml exec backup backup-once                                   # take a backup now
docker compose -f compose.production.yaml run --rm migrate migrate version                          # schema version (exits 1 if a migration failed half-way)
docker compose -f compose.production.yaml run --rm migrate migrate down 1                           # roll back one migration (stop api first)
docker compose -f compose.production.yaml logs -f api                                               # local copy of the logs
PIXELPACE_API_TAG=sha-abc1234 PIXELPACE_WEB_TAG=sha-def5678 docker compose -f compose.production.yaml up -d   # pin (or roll back to) a release
```

How settings reach the containers: every service reads `.env.production` as its environment, through `env_file`. The values that are facts of the stack (ports, `APP_ENV=production`, `VALKEY_ADDR`, the API's health URL, `TRUSTED_PROXY_COUNT=1`) are set in the compose file and win. Compose itself interpolates nothing from `.env.production`. The only `${}` in the file are the two optional image tags above, read from your shell.

Logs: Docker hands each container's output to Fluent Bit on `127.0.0.1:24224` (the `fluentd` logging driver, async). Containers start and keep running when Fluent Bit is down, and `docker logs` keeps a local copy. Each syslog line's app name is the container name, e.g. `/pixelpace-api-1`.

Restoring a backup:

```sh
docker compose -f compose.production.yaml stop api web
docker compose -f compose.production.yaml exec -T postgres pg_restore -U pixelpace -d pixelpace --clean --if-exists < backups/pixelpace-<timestamp>.dump
docker compose -f compose.production.yaml start api web
```

## Checks

```sh
make test   # docker compose config -q on both files, then the guards in compose_test.go
```

The guards check that:
- Development binds every port to loopback, mounts the checkouts and runs smtp4dev.
- Production builds nothing, runs no smtp4dev and publishes only Caddy plus Fluent Bit's loopback port.
- Every production service ships its logs, and migrate runs before the API.
- The inline Postgres and Valkey configs match `postgres/` and `valkey/`.
- `.env.production.example` covers what the stack needs.

CI runs them and, on `main`, publishes `trriplejay/pixelpace-backup` (`backup/`) with `latest` and `sha-<short>` tags.
