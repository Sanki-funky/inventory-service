# inventory-service

Šank stock movements, event store, counts and stock thresholds.

## Running

The service needs PostgreSQL. Start one in Docker, then apply the migrations and run the service:

```sh
docker run -d --name inventory-db -p 5435:5432 \
  -e POSTGRES_USER=inventory -e POSTGRES_PASSWORD=inventory -e POSTGRES_DB=inventory_db \
  postgres:19-alpine
go run ./cmd/api migrate
go run ./cmd/api
```

The container uses port `5435` on your machine, so it doesn't clash with a Postgres you may have
installed (`5432`) or with the catalog (`5433`) and sales (`5434`) containers. The default
`DATABASE_URL` points at it. Stop it with `docker stop inventory-db` and start it again with
`docker start inventory-db`; the data stays until you `docker rm` it.

The server listens on port `8083` and logs JSON to stdout. Stop it with Ctrl+C: it finishes in-flight requests before exiting. A second Ctrl+C stops it immediately.

It also starts while the database is down: `/health/ready` then answers `503` with the database
error, and turns `200` as soon as the database is back.

## Configuration

Settings come from environment variables. Every one is optional and has a working default, so the service starts with none set. An invalid value stops the service at startup with an error naming the variable.

| Variable           | Default | Meaning                                                 |
| ------------------ | ------- | ------------------------------------------------------- |
| `PORT`             | `8083`  | HTTP port for the API, health checks and metrics        |
| `LOG_LEVEL`        | `info`  | Minimum log level: `debug`, `info`, `warn` or `error`   |
| `SHUTDOWN_TIMEOUT` | `10s`   | How long in-flight requests get to finish after SIGTERM |
| `DATABASE_URL`     | `postgres://inventory:inventory@localhost:5435/inventory_db?sslmode=disable` | PostgreSQL connection URL. It holds the password, so it is never logged |

[.env.example](.env.example) lists them. For example:

```sh
PORT=9090 LOG_LEVEL=debug go run ./cmd/api
```

To add a setting, add a field to `Config` in [internal/config/config.go](internal/config/config.go) and one `read(...)` line in `FromLookup` (`readSecret(...)` if the value contains a password, so errors don't print it), then document it here and in `.env.example`.

## Logs

The service writes JSON lines to stdout, so they show up wherever you run it:

```sh
cd inventory-service
LOG_LEVEL=debug go run ./cmd/api
```

Raw JSON is hard to read, so pipe it through `jq` to get pretty, colored output:

```sh
LOG_LEVEL=debug go run ./cmd/api | jq
```

To see only errors:

```sh
go run ./cmd/api | jq 'select(.level == "ERROR")'
```

## Endpoints

| Endpoint            | Purpose                                                                                                                                                                   |
| ------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `GET /health/live`  | `200` with an empty body while the process can answer HTTP. Never checks dependencies. Kubernetes liveness probe.                                                         |
| `GET /health/ready` | `200 {"status":"ok"}` when the service can take traffic, which means the database answers a ping. `503` with the failing checks, or `{"status":"shutting down"}` once shutdown starts. Kubernetes readiness probe. |
| `GET /metrics`      | Prometheus metrics: `http_requests_total` and `http_request_duration_seconds` per route, plus Go runtime and process metrics.                                             |

```sh
curl -i http://localhost:8083/health/live
curl -i http://localhost:8083/health/ready
curl http://localhost:8083/metrics
```

Every request is logged with its method, path, route, status and duration. Health and metrics requests are logged at `debug` level so probes don't flood the logs.

## API

The REST API is described in [api/openapi.yaml](api/openapi.yaml). Every API request needs an
`X-Tenant-ID` header with the tenant's UUID, until login with Keycloak is in place.

| Endpoint                     | Purpose                                                                                       |
| ---------------------------- | --------------------------------------------------------------------------------------------- |
| `GET /stock?locationId=...`  | The stock of every ingredient at a location                                                   |
| `POST /stock/counts`         | Record a count: set each listed ingredient's stock to what was counted. The first is the opening stock |

Quantities are whole numbers in the ingredient's unit (g, ml or pcs), the same as in catalog's
recipes. Inventory only stores ingredient ids; names and units come from catalog's `GET /ingredients`.

```sh
TENANT=0193f3c2-1111-7000-8000-00000000000a
LOCATION=0193f3c2-5555-7000-8000-000000000001
curl -X POST http://localhost:8083/stock/counts -H "X-Tenant-ID: $TENANT" -d '{
  "locationId": "'$LOCATION'",
  "lines": [
    {"ingredientId": "0193f3c2-2222-7000-8000-000000000001", "quantity": 1000},
    {"ingredientId": "0193f3c2-2222-7000-8000-000000000002", "quantity": 2000}
  ]
}'
curl "http://localhost:8083/stock?locationId=$LOCATION" -H "X-Tenant-ID: $TENANT"
```

### How stock is stored

- `stock_movements` is the history: one row per change of one ingredient at one location, never
  changed or deleted. A count adds the difference from the expected stock; a sale (soon) adds a
  negative delta.
- `stock_levels` is the current stock, one row per ingredient and location. Every movement updates
  its row in the same transaction, so it always equals the sum of the movements, and reading the
  stock doesn't have to add up the history.
- `processed_events` will record the events inventory has applied, so a `sales.completed` event
  delivered twice is deducted once.

The migrations use `uuidv7()` and `RETURNING old.*`, so they need PostgreSQL 18 or newer.

## Layout

```text
cmd/api/                    main: config, logger, wiring, signal handling, the migrate command
internal/config/            environment variables -> Config
internal/domain/            stock movements, levels and counts, with their rules
internal/usecase/           the operations (count, list) and the interfaces they need
internal/tenant/            the request's tenant, carried in its context
internal/adapters/postgres/ connection pool, running migrations, the stock repository
internal/web/httpapi/       routes, tenant middleware, REST handlers, health, metrics, server lifecycle
migrations/                 SQL migrations, embedded in the binary (see its README)
api/                        contracts: openapi.yaml for REST
```

Dependencies point inward, as described in the platform [development guide](https://github.com/Sanki-funky/platform/blob/main/docs/development.md). The NATS consumer will go in `internal/adapters/nats` and the catalog client in `internal/adapters/catalog`.

## Tests

```sh
go test ./...
```

The database tests in `internal/adapters/postgres` need a real Postgres and are skipped without one.
With the container from [Running](#running) started:

```sh
TEST_DATABASE_URL=postgres://inventory:inventory@localhost:5435/inventory_db?sslmode=disable go test ./...
```

Each test creates its own empty database on that server and drops it at the end, so the data in
`inventory_db` is never touched.
