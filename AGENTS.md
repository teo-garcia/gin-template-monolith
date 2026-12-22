# Gin monolith

Started from
[`gin-template-monolith`](https://github.com/teo-garcia/gin-template-monolith).
Setup, commands, and settings are in the README.

The tasks module is the worked example: `internal/modules/tasks` (handler,
service, repository, types). Copy its shape for a new
module, and delete it once the project has its own.

## Done means

- `make check` passes. It needs no database.
- `make test-integration` passes when SQL or a repository changes. Use a
  migrated PostgreSQL database ending in `_test`. The test targets use
  `TEST_DATABASE_URL` or `.env.test`, never an inherited `DATABASE_URL`.

## API contract

Clients, and the types generated from `/openapi.json`, depend on these:

- Success and error envelopes. A `422` has `error: "ValidationError"` and
  `errors`, a map from each field to an array of messages.
- camelCase fields, string ids, unknown fields rejected, errors without SQL or
  stack traces.
- Every new endpoint is documented exactly: required and nullable fields, enums,
  and the error responses it can return.

CI runs the shared suite against the production build, including PostgreSQL and
Redis outages. It exercises `/api/v1/tasks`, so remove the "Shared backend
conformance" step when you delete the tasks module.

## Data

- Add a numbered pair (`.up.sql` and `.down.sql`) in `migrations/`. Applied
  migrations are permanent: change the schema with a new pair. Migrations run as
  their own step (`make db-deploy`), never at application startup.

## Gotchas

- `internal/shared/openapi/openapi.go` is written by hand. A route is not finished
  until it is described there.
- `.golangci.yml` is generated and ignored by git. Change lint rules in
  `golangci.overrides.yml`, then run `make lint-sync`.
- For an update field that can be cleared with `null`, use `OptionalString`; a
  plain pointer cannot tell `null` from a missing field.
- Read request bodies with the tasks handler's `decodeBody`, which maps each kind
  of bad body to the right status. Gin's own binding does not.
- Redis is optional at runtime. Code that uses it must keep the request working
  when it is down.
