<div align="center">

# Gin Template Monolith

**Production-ready Gin monolith with GORM, migrations, Redis, health checks, metrics, and traces**

[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white)](https://go.dev)
[![Gin](https://img.shields.io/badge/Gin-1.12-00ADD8?logo=go&logoColor=white)](https://gin-gonic.com)
[![PostgreSQL](https://img.shields.io/badge/PostgreSQL-18-336791?logo=postgresql&logoColor=white)](https://postgresql.org)

Part of the [@teo-garcia/stack](https://github.com/teo-garcia/stack) ecosystem

</div>

---

## Features

| Category          | Technologies                                                        |
| ----------------- | ------------------------------------------------------------------- |
| **Framework**     | Gin 1.12, `net/http`, go-playground/validator                        |
| **Database**      | PostgreSQL 18, GORM, golang-migrate (embedded SQL)                   |
| **Redis**         | go-redis/v9 for rate limiting and cache                              |
| **Observability** | `log/slog` JSON logs, Prometheus, OpenTelemetry (OTLP/HTTP)          |
| **Type Safety**   | Go 1.27, generics on the pagination envelope, typed domain errors    |
| **Testing**       | stdlib `testing`, `httptest`, race detector, in-memory repositories  |
| **Code Quality**  | `golangci-config-shared` (lint + format), `gotest-config-shared`     |
| **DevOps**        | Docker (multi-stage), Compose, GitHub Actions CI/CD                  |

---

## Requirements

- Go 1.27.5+
- Docker and Docker Compose
- PostgreSQL 18 + Redis (via Compose)

---

## Quick Start

```bash
cp .env.example .env
cp .env.test.example .env.test
docker compose up -d db redis
make db-deploy
make db-seed
make dev
```

The app starts on `http://localhost:3000`. Open [Swagger UI](http://localhost:3000/docs)
to try requests interactively. Expand `POST /api/v1/tasks`, select **Try it out**,
and execute the example to create a task. Replace the title with spaces and
execute again to see the validation error. The OpenAPI document is at
`/openapi.json`, and the Go binary serves the Swagger UI assets locally.

Docs are enabled by default in development and disabled by default in
production, including the production Compose setup. Set `DOCS_ENABLED` to
`true` or `false` to override the default. Swagger UI sends requests to the
current origin unless you set `OPENAPI_SERVER_URL`.

Or run the whole stack in containers:

```bash
make docker-dev
```

---

### PostgreSQL integration tests

Use a dedicated database whose name ends in `_test`. Local Compose creates
`gin_monolith_test` when it initializes a new volume. Check that the URL in
`.env.test` points to that database before applying migrations.

```bash
test -s .env.test && env -u DATABASE_URL make db-deploy ENV_FILE=.env.test
make test-integration
make coverage-integration
```

The test targets ignore an inherited `DATABASE_URL`. They take the URL from
`.env.test` or an explicit `TEST_DATABASE_URL` (which takes precedence).
CI migrates the same database separately. The test checks the connected
database name and uses a temporary copy of the migrated tasks table inside
a transaction. Normal checks require no running database.

## Scripts

| Command | Description |
| --- | --- |
| `make dev` | Load `.env` and start the API |
| `make build` | Build the production binary into `./bin` |
| `make start` | Run the production binary |
| `make check` | Single CI gate: lint + format check + tests + coverage |
| `make test` | Unit tests with `-race -shuffle=on` (no infrastructure needed) |
| `make test-integration` | Repository tests in a dedicated PostgreSQL test database |
| `make coverage` | Unit coverage in `coverage/` (text, LCOV and HTML), independent of `DATABASE_URL` |
| `make coverage-integration` | Include PostgreSQL repository tests in the coverage report |
| `make lint-check` | Run linters |
| `make format` | Apply gofumpt + gci |
| `make format-check` | Verify formatting without writing |
| `make lint-sync` | Regenerate `.golangci.yml` from `golangci-config-shared` |
| `make db-migrate` | Apply pending migrations locally |
| `make db-deploy` | Apply migrations (pre-deploy step; idempotent) |
| `make db-rollback` | Roll back all migrations (local/test only) |
| `make db-version` | Print the current schema version |
| `make db-seed` | Load deterministic sample data |
| `make docker-dev` | Start the full development stack |
| `make docker-build` | Build the production image |

`make help` lists every target.

---

## API

- `GET /health`, `GET /health/live`, `GET /health/ready` — health
- `GET /metrics` — Prometheus text
- `GET /docs`, `GET /openapi.json` — API documentation
- `GET /api/v1/tasks?page=1&pageSize=20&status=PENDING&priority=1` — paginated list
- `POST /api/v1/tasks` — create
- `GET /api/v1/tasks/{id}` — get one
- `PATCH /api/v1/tasks/{id}` — partial update
- `DELETE /api/v1/tasks/{id}` — soft delete

Success envelope:
`{success, statusCode, timestamp, path, method, data, meta{requestId, version, duration}}`

Error envelope:
`{success: false, statusCode, timestamp, path, method, message, error, errors?, meta{requestId}}`

Every `422` has `error: "ValidationError"` and `errors` as a map from the JSON
field (or query parameter, or `body`) to a list of messages. Task ids are strings.

Paginated `data`: `{data, meta: {total, page, pageSize}}`

`error` is a stable machine-readable class: `ValidationError`, `BadRequestError`,
`UnauthorizedError`, `ForbiddenError`, `NotFoundError`, `ConflictError`,
`RateLimitError`, `TimeoutError`, `DatabaseError`, `InternalServerError`,
`MethodNotAllowedError`.

Invalid input never reaches the database. Wrong JSON types, unknown fields, null
characters, blank or over-long text, and a bad `page`, `pageSize`, `status`, or
`priority` are `422`. Syntactically broken JSON is `400`, a non-JSON content
type is `415`, a body over 1 MiB is `413`, and an unknown or malformed task id
is `404`. In `PATCH`, an omitted field is unchanged and `description: null`
clears it; `null` for any other field is `422`. Timestamps are UTC.

Health and metrics responses are deliberately **not** enveloped — orchestrators
and scrapers parse them directly.

---

## Structure

```
cmd/
  api/          service entrypoint, graceful shutdown
  migrate/      migration runner (pre-deploy step)
  seed/         deterministic sample data
internal/
  config/       env loading and fail-fast validation
  server/       router assembly, docs page
  modules/
    tasks/      handler -> service -> repository
  shared/
    httpx/      response envelopes, typed API errors, responders
    middleware/ request id, logging, errors, CORS, security, throttle, timeout
    health/     health contract
    metrics/    Prometheus registry and instrumentation
    logging/    slog setup
    tracing/    OpenTelemetry setup
    database/   GORM connection pool, migrator
    openapi/    OpenAPI document builder
migrations/     embedded SQL migrations
```

Layer rules: handlers only translate HTTP to service calls; business rules live
in the service; SQL lives in the repository; error rendering lives in the error
middleware. Add a domain by copying `internal/modules/tasks`.

---

## Migration Safety

Run migrations as a pre-deploy step with `make db-deploy` **before** the new
version starts. Never run them from application startup, request handlers, the
seed command, or test setup.

Production migrations must be backward-compatible with the running version.
Expand-contract across at least two deploys: add nullable columns/tables/indexes
before code uses them, backfill explicitly, deploy code that stops reading the
old shape, then narrow or drop the schema in a later release.

`make db-deploy` is idempotent — running it with nothing pending succeeds.
Rollback means restoring a known-good backup plus deploying compatible code, or
applying a forward-fix migration. `make db-rollback` is local/test only and
refuses to run when `APP_ENV=production`.

If a migration fails part-way the schema is marked dirty; the runner then
refuses to proceed until a human resolves it.

---

## Environment

Copy `.env.example` to `.env`. `make dev`, `make start`, and the database targets
load `.env` automatically. Configuration is validated at startup and the process refuses to
boot on a bad value — all problems are reported at once, not one per restart.

`DATABASE_URL` is the canonical database address and has no default.

For local runs and development Compose, `PORT` selects the application port
(default 3000). With `docker-compose.prod.yml`, nginx publishes `HTTP_PORT`
(default 8080) and connects to the app internally on port 3000.

### Environment promotion checklist

| Variable | development | staging / production |
| --- | --- | --- |
| `APP_ENV` | `development` | `staging` / `production` |
| `DATABASE_URL` | local Compose credentials | managed instance, rotated secret, never reused from local |
| `CORS_ORIGIN` | `http://localhost:3000` | explicit origin list; `*` is rejected in production |
| `DOCS_ENABLED` | `true` by default | `true` by default in staging, `false` by default in production |
| `OPENAPI_SERVER_URL` | current origin by default | optional public API base URL |
| `LOG_LEVEL` / `LOG_JSON` | `info` / `false` | `info` / `true` |
| `THROTTLE_LIMIT` / `THROTTLE_TTL` | `100` / `60` | tune to real traffic |
| `TRUST_PROXY_HOPS` | `0` | `1` behind the bundled nginx; the number of proxies in front of the app |
| `REDIS_PASSWORD` | empty | required |
| `OTEL_ENABLED` / `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` | `false` / local collector | `true` / the environment's collector |

### Container Releases

Pushing a `vX.Y.Z` tag verifies the production image, then publishes semver tags
to `ghcr.io/<owner>/<repository>` with an SBOM and provenance attestation. Run
`make db-deploy` as a separate pre-deploy step. Roll back application code by
deploying a prior immutable image digest; keep database changes compatible with
both versions.

---

## Observability

- Structured JSON logs via `log/slog`; `LOG_LEVEL` controls verbosity and
  `LOG_JSON=false` gives readable local output. Request events include trace and
  span IDs when tracing is active, and omit query strings and client IPs.
- `X-Request-ID` round-trips: an inbound value that matches
  `^[A-Za-z0-9._-]{1,128}$` is preserved, otherwise one is generated. It appears in every log line and in `meta.requestId`.
- Prometheus at `/metrics`: `http_requests_total`,
  `http_request_duration_seconds` (explicit buckets, so p95/p99 work),
  `http_requests_in_flight`, plus Go and process collectors. The `route` label
  is the matched pattern (`/api/v1/tasks/:id`), never a concrete id, so
  cardinality stays bounded.
- OpenTelemetry traces over OTLP/HTTP with W3C trace-context propagation, off by
  default and enabled with `OTEL_ENABLED=true`.
- Attach to the shared local stack with
  `docker compose -f docker-compose.yml -f docker-compose.observability.yml up`.
  If you also use the production override, leave `PORT` at 3000 so the
  Prometheus discovery label matches the internal listener. Change
  `HTTP_PORT` for public access.

---

## Security

- Security headers on every response: CSP, `X-Content-Type-Options`,
  `X-Frame-Options`, `Referrer-Policy`, COOP/CORP, `Permissions-Policy`. HSTS is
  emitted only over TLS.
- CORS reflects exactly one allow-listed origin at a time and never the
  wildcard; unlisted origins receive no CORS headers at all.
- Rate limiting is Redis-backed (fixed window per client IP) with
  `X-RateLimit-*` and `Retry-After` headers. Health, metrics, and docs are
  exempt so scrapes keep working under load. With `TRUST_PROXY_HOPS=0` the key
  is the socket address and `X-Forwarded-For` is ignored. With `N`, the Nth
  entry from the right is used (1 is the entry nginx appended); a shorter chain
  or an invalid entry falls back to the socket address.
- Redis outage: Redis calls time out after `REDIS_TIMEOUT` (1s). Rate limiting
  fails **open** with a warning in the log, so the API keeps working, and
  `/health/ready` returns 503. Database outage: connections give up after
  `DATABASE_CONN_TIMEOUT` (3s), requests fail with an enveloped 500, and
  readiness returns 503. Both dependencies are picked up again on their own.
- Request timeouts propagate through the request context, so database queries
  unwind with the request instead of outliving it.
- Errors never expose stack traces, SQL, driver text, or connection strings;
  the cause is logged server-side and the client gets a safe message.

---

## Shared Configuration

Lint and format settings come from **`golangci-config-shared`** (one package for
both, as golangci-lint v2 owns `run` and `fmt` from a single config — the same
way `ruff` owns lint and format for the Python templates). Test and coverage
settings come from **`gotest-config-shared`**.

`.golangci.yml` is generated by `make lint-sync` and gitignored. Put
repository-specific lint rules in `golangci.overrides.yml`; the generator
deep-merges that overlay onto the shared baseline. `make check` also obtains its
coverage flags and reporters from `gotest-config-shared`, so local and CI checks
exercise the same shared contract.

---

## After Creating From This Template

1. Rename the module: replace `github.com/teo-garcia/gin-template-monolith` in
   `go.mod` and all imports.
2. Update the Compose container names, `APP_NAME` and `OTEL_SERVICE_NAME`.
   Match the database in `DATABASE_URL` to `DATABASE_NAME`. Keep the separate
   `_test` database in `.env.test.example`, `.env.test` and
   `docker/init-test-db.sql` in sync.
3. Replace `internal/modules/tasks`, its routes, OpenAPI entries, tests and
   seed data. Keep `cmd/seed` buildable for Docker.
   - **Before any migrations have been applied**, replace both
     `000001_create_tasks` and `000002_widen_task_title` pairs in `migrations/`
     with a numbered pair such as `000001_create_deliveries.up.sql` and
     `000001_create_deliveries.down.sql`. The second sample migration
     depends on the first. SQL files are embedded at build time. Run
     `make db-deploy` twice on a fresh database and check `make db-version`.
   - **If migrations have already been applied**, keep their history intact.
     Add a new numbered pair for each schema change.
   - In `.github/workflows/ci.yml`, adapt the row preservation check and
     `TestGORMRepositoryLifecycle` assertion to the new domain. Replace the
     task-specific shared conformance step with checks for your own API.
4. Decide `DOCS_ENABLED` per environment. Set `OPENAPI_SERVER_URL` if the
   documented API uses a different base URL.
5. Review the environment promotion checklist above before the first deploy.

**Non-goals:** this template does not include authentication, background
workers, or multi-tenancy.

---

## License

MIT © teo-garcia
