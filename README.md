# inventory-service

Šank stock movements, event store, counts and stock thresholds.

## Running

The service needs PostgreSQL and NATS with JetStream. Start them in Docker, then apply the
migrations and run the service:

```sh
docker run -d --name inventory-db -p 5435:5432 \
  -e POSTGRES_USER=inventory -e POSTGRES_PASSWORD=inventory -e POSTGRES_DB=inventory_db \
  postgres:19-alpine
docker run -d --name sank-nats -p 4222:4222 nats:2-alpine -js
go run ./cmd/api migrate
go run ./cmd/api
```

If sales-service's README already started a NATS container (`sales-nats`), use that one instead:
both services must use the same NATS server. To deduct sales, catalog-service must run too
(`CATALOG_URL`).

The container uses port `5435` on your machine, so it doesn't clash with a Postgres you may have
installed (`5432`) or with the catalog (`5433`) and sales (`5434`) containers. The default
`DATABASE_URL` points at it. Stop it with `docker stop inventory-db` and start it again with
`docker start inventory-db`; the data stays until you `docker rm` it.

The server listens on port `8083` and logs JSON to stdout. Stop it with Ctrl+C: it finishes in-flight requests before exiting. A second Ctrl+C stops it immediately.

It also starts while the database is down: `/health/ready` then answers `503` with the database
error, and turns `200` as soon as the database is back.

NATS and catalog aren't readiness checks on purpose: while either is down, `GET /stock` still works,
and sales wait in the JetStream stream until inventory can apply them.

## Docker

```sh
docker build -t inventory-service .
docker run --rm -p 8083:8083 inventory-service
```

Inside the container, `localhost` is the container itself. To reach the database container from
[Running](#running), put both on one Docker network and use the database container's name as the host:

```sh
docker network create sank-local
docker network connect sank-local inventory-db
docker run --rm -p 8083:8083 --network sank-local \
  -e DATABASE_URL='postgres://inventory:inventory@inventory-db:5432/inventory_db?sslmode=disable' \
  inventory-service
```

The image is built for your machine's architecture. The cluster runs on
`linux/amd64`, so build for that when the image is going there:

```sh
docker build --platform linux/amd64 -t inventory-service .
```

The final image is based on distroless and contains only the binary. It has
no shell, so use `kubectl logs` or `docker logs` instead of exec-ing into it.

## Kubernetes

The Helm chart is in [helm/](helm/). Its defaults in `values.yaml` work on a local
[kind](https://kind.sigs.k8s.io/) cluster. In the cloud, the dev and prod settings come from
`platform/deploy/environments/<env>/inventory-service.yaml`, and CI sets the image. See the platform
[deployment guide](https://github.com/Sanki-funky/platform/blob/main/docs/deployment.md).

To try it locally, run this in the workspace folder (the one that contains `inventory-service/`):

```sh
kind create cluster --name sank
docker build -t inventory-service:dev inventory-service
kind load docker-image inventory-service:dev --name sank
kind load docker-image postgres:19-alpine --name sank   # optional: saves pulling it inside kind
helm upgrade --install inventory inventory-service/helm -n sank --create-namespace --wait
helm test inventory -n sank --logs
kubectl -n sank port-forward svc/inventory 8083:8083
```

After changing the code, rebuild and load the image again, then restart the pods with
`kubectl -n sank rollout restart deploy/inventory`. The tag stays `dev`, so Helm alone doesn't see a change.
Remove the cluster with `kind delete cluster --name sank`.

The Service is called `inventory`, so other services in the same namespace reach it at
`http://inventory:8083`. On shutdown the pod first waits `preStopSleepSeconds` (5 s) so Kubernetes
can stop routing to it, then gets SIGTERM and finishes in-flight requests within `SHUTDOWN_TIMEOUT`.
`terminationGracePeriodSeconds` (30 s) must stay longer than both together.

The chart points inventory at `nats://nats:4222` and `http://catalog:8080` (`peers:` in
[helm/values.yaml](helm/values.yaml)). Without NATS in the namespace, the service still starts and
serves `GET /stock`; it keeps trying to connect, and sales are deducted once NATS is there.

### Database

The chart runs inventory's own Postgres next to it: a Deployment and a Service called `inventory-db`,
with a 1 GiB volume. The `inventory-db` Secret holds the password and the `DATABASE_URL` built from it.
The chart picks a random password on the first install and keeps it on upgrades, so no password is
in git.

Before the API starts, each pod runs `inventory-service migrate` as an initContainer called `migrate`.
It waits up to a minute for the database, applies the new migrations from [migrations/](migrations/)
and exits. When several pods start at once, a Postgres lock makes them take turns. If a migration
fails, the new pods don't start and the old ones keep serving.

```sh
kubectl -n sank logs deploy/inventory -c migrate                                  # what migrate did
kubectl -n sank exec -it deploy/inventory-db -- psql -U inventory -d inventory_db     # look at the data
```

`helm uninstall` deletes the volume, and with it the data.

To use a database outside the cluster (such as Cloud SQL later), set `postgresql.enabled: false`,
create a Secret with a `DATABASE_URL` key by hand, and set `database.existingSecret` to its name.

## Configuration

Settings come from environment variables. Every one is optional and has a working default, so the service starts with none set. An invalid value stops the service at startup with an error naming the variable.

| Variable           | Default | Meaning                                                 |
| ------------------ | ------- | ------------------------------------------------------- |
| `PORT`             | `8083`  | HTTP port for the API, health checks and metrics        |
| `LOG_LEVEL`        | `info`  | Minimum log level: `debug`, `info`, `warn` or `error`   |
| `SHUTDOWN_TIMEOUT` | `10s`   | How long in-flight requests get to finish after SIGTERM |
| `DATABASE_URL`     | `postgres://inventory:inventory@localhost:5435/inventory_db?sslmode=disable` | PostgreSQL connection URL. It holds the password, so it is never logged |
| `NATS_URL`         | `nats://localhost:4222` | NATS server with JetStream for the `sales.completed` events. Never logged, as it may hold credentials |
| `CATALOG_URL`      | `http://localhost:8080` | catalog-service's base URL, asked for the recipe of each product sold |
| `CATALOG_GRPC_ADDR` | empty  | catalog-service's gRPC address, such as `localhost:9080`. When set, recipes come over gRPC instead of `CATALOG_URL` |
| `CATALOG_TIMEOUT`  | `2s`    | How long one recipe lookup waits for catalog before giving up; the sale is retried later |

[.env.example](.env.example) lists them. For example:

```sh
PORT=9090 LOG_LEVEL=debug go run ./cmd/api
```

To add a setting, add a field to `Config` in [internal/config/config.go](internal/config/config.go) and one `read(...)` line in `FromLookup` (`readSecret(...)` if the value contains a password, so errors don't print it), then document it here and in `.env.example`. If it needs a value in Kubernetes, add it under `config:` in [helm/values.yaml](helm/values.yaml) too.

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
- `processed_events` records the events inventory has applied, so a `sales.completed` event
  delivered twice is deducted once.

## Events

Inventory consumes [`sales.completed`](https://github.com/Sanki-funky/sales-service/blob/main/api/events/README.md)
from sales-service, schema version 1, on the JetStream stream `SALES` with the durable consumer
`inventory`. If sales hasn't created the stream yet, inventory creates it with the same settings.
JetStream remembers which events inventory acknowledged, so after a restart or an outage it picks
up where it left off.

For each event inventory:

1. Reads and checks it. A message that can't be read, or breaks the schema's rules (such as a
   quantity of 0), is dropped (`Term`) and logged as an error. It can never succeed.
2. Skips it if its `eventId` is in `processed_events`: the event was applied before.
3. Asks catalog for exactly the recipe version of each line, as the event's tenant, and adds up
   the ingredients. Over gRPC (`sank.catalog.v1.RecipeService/GetRecipe`, with `x-tenant-id`
   metadata) when `CATALOG_GRPC_ADDR` is set, otherwise over REST
   (`GET /products/{id}/recipe?version=N`). Both treat answers the same way.
4. In one transaction, saves the `eventId` in `processed_events`, lowers each ingredient's
   `stock_levels` row and adds a `sale` movement. Then it acknowledges the message.

If catalog or the database is unavailable, the message is redelivered later (`NakWithDelay`), after
2 s, then 4 s, 8 s and so on, up to a minute. If catalog doesn't have the recipe version (404), the
sale is dropped and logged: versions never change, so asking again won't help.

Stock can go below zero: the till keeps selling even when a count was off or no count was made.

To try it with sales-service and catalog-service running, sell two cappuccinos (recipe version 1:
18 g coffee, 150 ml milk) and look at the stock: coffee goes down by 36 and milk by 300. Stop
inventory before the sale and start it again afterwards: the stock still goes down, once.

The migrations use `uuidv7()` and `RETURNING old.*`, so they need PostgreSQL 18 or newer.

## Layout

```text
cmd/api/                    main: config, logger, wiring, signal handling, the migrate command
internal/config/            environment variables -> Config
internal/domain/            stock movements, levels, counts, recipes and sales, with their rules
internal/usecase/           the operations (count, list, apply a sale) and the interfaces they need
internal/tenant/            the request's tenant, carried in its context
internal/adapters/postgres/ connection pool, running migrations, the stock and sale repositories
internal/adapters/catalog/  REST and gRPC clients that fetch a recipe version from catalog-service
internal/adapters/events/   reads sales.completed messages into domain types
internal/adapters/nats/     NATS connection and the sales.completed consumer
internal/web/httpapi/       routes, tenant middleware, REST handlers, health, metrics, server lifecycle
migrations/                 SQL migrations, embedded in the binary (see its README)
api/                        contracts: openapi.yaml for REST
helm/                       Helm chart: Deployment, Service, smoke test (helm test)
```

Dependencies point inward, as described in the platform [development guide](https://github.com/Sanki-funky/platform/blob/main/docs/development.md).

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

## CI/CD

[.github/workflows/ci-cd.yml](.github/workflows/ci-cd.yml) runs on every pull request, on every push to `main` (a merged PR) and when started by hand. The whole plan is in `platform/docs/deployment.md`.

- **test:** `gofmt`, `go vet` and `go test -race`, with a Postgres service container for the database tests. It also lints and renders the Helm chart with its defaults and with the dev and prod values from the platform repo (`platform/deploy/environments/<env>/inventory-service.yaml`).
- **build:** builds the Docker image. On a PR the image is thrown away. On `main` it's pushed to Artifact Registry as `inventory-service:<commit SHA>`.
- **deploy-dev** (only on `main`): installs that image into namespace `dev` on GKE with `helm upgrade --install`, using `platform/deploy/environments/dev/inventory-service.yaml`, then runs `helm test`.
- **deploy-prod** (only when started by hand): **Actions → this workflow → Run workflow** on `main`. It deploys an image that's already in the registry to namespace `prod`, with the prod values. Leave `image_tag` empty to deploy the current commit, or give an older full commit SHA to roll back. The job waits until the other teammate approves it in the `prod` environment.

GitHub logs in to Google Cloud without stored keys (Workload Identity Federation). The IDs it needs are organization variables, set from the Terraform output in `platform/infra/terraform`.

Run the same checks locally before pushing, from the workspace folder:

```sh
cd inventory-service
test -z "$(gofmt -l .)" && go vet ./... && TEST_DATABASE_URL=postgres://inventory:inventory@localhost:5435/inventory_db?sslmode=disable go test -race ./...
helm lint helm --strict -f ../platform/deploy/environments/dev/inventory-service.yaml
```

Dependabot ([.github/dependabot.yml](.github/dependabot.yml)) opens weekly PRs that update the actions, Go modules and Docker base images.
