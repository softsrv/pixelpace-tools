# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

pixelpace-tools runs PixelPace as a whole. It holds no application code. [pixelpace-web](https://github.com/softsrv/pixelpace-web) (the pages) and [pixelpace-api](https://github.com/softsrv/pixelpace-api) (the JSON API, with the migrations) are separate repositories, checked out next to this one as `../pixelpace-web` and `../pixelpace-api`.

## Commands

Always `docker compose` (plugin, Compose ≥ 2.24; buildx ≥ 0.17 for dev builds), never `docker-compose`. `-f` goes before the subcommand.

```bash
docker compose -f compose.development.yaml up --build   # dev stack: web and api under air on the mounted checkouts, smtp4dev, loopback ports
docker compose -f compose.development.yaml down -v      # stop and wipe the dev database
docker compose -f compose.production.yaml up -d         # production: published images, needs .env.production beside it
make test                                               # docker compose config -q on both files, then go test ./... (compose_test.go)
```

## Layout

| Path | Purpose |
|---|---|
| `compose.development.yaml` | Project `pixelpace-dev`. web and api are built from `Dockerfile.dev` in their checkouts and mounted at `/src` (air). Also migrate (the API checkout's `go run ./cmd/api migrate up`), postgres, valkey and smtp4dev. Every port is on 127.0.0.1. Config files are mounted from `postgres/` and `valkey/` |
| `.env.development` | Committed, development-only values for every dev service. `.env.development.local` (gitignored, optional) overrides it |
| `compose.production.yaml` | Project `pixelpace`. caddy, web, api, migrate (automatic, before the API), postgres, valkey, backup, and logs (Fluent Bit). Images only. Every config is inline (`configs: content:`), so a server needs only this file and `.env.production` |
| `.env.production.example` | Template for the server's `.env.production` (gitignored) |
| `postgres/postgresql.conf`, `valkey/valkey.conf` | Backing-service settings. Dev mounts them; production carries identical inline copies, so edit both (the test checks) |
| `backup/` | The backup image (`trriplejay/pixelpace-backup`, published by CI on `main`): pg_dump with `DATABASE_URL`, rclone off-site using `BACKUP_S3_*` |
| `compose_test.go` | Guards for both files, read before interpolation (see below) |

## How the pieces connect

- The browser loads pages from web and calls the API **directly**: `fetch` with credentials, and the race WebSocket. The web container never proxies. It only serves pages and checks `API_HEALTH_URL` over the network to log when the API is down.
- The API's session cookies are `SameSite=Lax`, so web and API must be same-site: `localhost:8080` and `localhost:8081` in dev, and `WEB_BASE_URL`/`API_BASE_URL` (e.g. `pixelpace.app` and `api.pixelpace.app`) in production. The API allows only `WEB_BASE_URL`'s origin, plus `CORS_ALLOWED_ORIGINS`, to send credentialed and state-changing requests.
- The web app reads `API_URL`, falling back to `API_BASE_URL`, the name the shared env files use.
- Migrations belong to pixelpace-api and are embedded in its binary. The migrate service runs that binary's `migrate up` subcommand. In dev it uses `go run` on the checkout. In production it runs the same `trriplejay/pixelpace-api` image and tag as the api service, so the schema always matches the API version. There is no separate migrations image.

## Rules the guards enforce

- **Production interpolates nothing but the image tags.** `env_file` feeds container environments only; compose's own `${}` comes from the shell. So the only `${}` allowed are `${PIXELPACE_WEB_TAG:-latest}` and `${PIXELPACE_API_TAG:-latest}`. Anything a container must expand itself is escaped `$$`. For example, the migrate entrypoint uses `$$DATABASE_URL`, Caddy `{$$WEB_BASE_URL}`, and Fluent Bit `$${PIXELPACE_SYSLOG_HOST}`.
- **Exposure.** Only caddy publishes public ports (80, 443, 443/udp). logs publishes `127.0.0.1:24224`, because the Docker daemon connects from the host. Nothing else publishes anything. In dev every port is on loopback.
- **Logging.** Every production service except logs uses `logging: *logging`: the `fluentd` driver at `127.0.0.1:24224` with `fluentd-async: "true"` and a `{{.Name}}` tag. logs itself uses json-file. Add `*logging` to any new service.
- **Ordering.** api waits for migrate (`service_completed_successfully`), and migrate waits for a healthy postgres. web has no `depends_on`: it must serve pages while the API is down.
- Production builds nothing and runs no smtp4dev.
- `.env.production.example` lists every setting the stack needs. `.env.production`, `.env.development.local` and `backups/` are gitignored.

## Environment notes

- Every service gets the whole env file. Facts of the stack (ports, `APP_ENV`, `VALKEY_ADDR`, `API_HEALTH_URL`, `TRUSTED_PROXY_COUNT`) go in `environment:` and override it.
- `POSTGRES_PASSWORD` and the password inside `DATABASE_URL` must match. Postgres only reads it when the volume is first created.

## Constraints

- Pin image versions: `postgres:17-alpine` (a major upgrade needs a dump and restore), `valkey/valkey:9-alpine`, `caddy:2.11-alpine`, `fluent/fluent-bit:5.2`, `rnwood/smtp4dev:v3`. The backup image's `FROM` must match the Postgres major.
- No secrets in the repository. `.env.development` holds development-only values; real ones go in `.env.development.local` or `.env.production`.
