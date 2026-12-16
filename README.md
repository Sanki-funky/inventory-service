# inventory-service

Šank stock movements, event store, counts and stock thresholds.

## Running

```sh
go run ./cmd/api
```

The server listens on port `8083` and logs JSON to stdout. Stop it with Ctrl+C: it finishes in-flight requests before exiting. A second Ctrl+C stops it immediately.

## Docker

```sh
docker build -t inventory-service .
docker run --rm -p 8083:8083 inventory-service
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

## Configuration

Settings come from environment variables. Every one is optional and has a working default, so the service starts with none set. An invalid value stops the service at startup with an error naming the variable.

| Variable           | Default | Meaning                                                 |
| ------------------ | ------- | ------------------------------------------------------- |
| `PORT`             | `8083`  | HTTP port for the API, health checks and metrics        |
| `LOG_LEVEL`        | `info`  | Minimum log level: `debug`, `info`, `warn` or `error`   |
| `SHUTDOWN_TIMEOUT` | `10s`   | How long in-flight requests get to finish after SIGTERM |

[.env.example](.env.example) lists them. For example:

```sh
PORT=9090 LOG_LEVEL=debug go run ./cmd/api
```

To add a setting, add a field to `Config` in [internal/config/config.go](internal/config/config.go) and one `read(...)` line in `FromLookup`, then document it here and in `.env.example`. If it needs a value in Kubernetes, add it under `config:` in [helm/values.yaml](helm/values.yaml) too.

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
| `GET /health/ready` | `200 {"status":"ok"}` when the service can take traffic. `503` with the failing checks, or `{"status":"shutting down"}` once shutdown starts. Kubernetes readiness probe. |
| `GET /metrics`      | Prometheus metrics: `http_requests_total` and `http_request_duration_seconds` per route, plus Go runtime and process metrics.                                             |

```sh
curl -i http://localhost:8083/health/live
curl -i http://localhost:8083/health/ready
curl http://localhost:8083/metrics
```

Every request is logged with its method, path, route, status and duration. Health and metrics requests are logged at `debug` level so probes don't flood the logs.

## Layout

```text
cmd/api/              main: config, logger, wiring, signal handling
internal/config/      environment variables -> Config
internal/web/httpapi/ routes, health, metrics, request logging, server lifecycle
helm/                 Helm chart: Deployment, Service, smoke test (helm test)
```

Business code will go in `internal/domain` and `internal/usecase`, and PostgreSQL/NATS code in `internal/adapters`, as described in the platform [development guide](https://github.com/Sanki-funky/platform/blob/main/docs/development.md).

## Tests

```sh
go test ./...
```

## CI

[.github/workflows/ci-cd.yml](.github/workflows/ci-cd.yml) runs on every pull request and on every push to `main`:

- **test:** `gofmt`, `go vet` and `go test -race`. It also lints and renders the Helm chart with its defaults and with the dev and prod values from the platform repo (`platform/deploy/environments/<env>/inventory-service.yaml`).
- **build:** builds the Docker image. It isn't pushed anywhere yet.

Run the same checks locally before pushing, from the workspace folder:

```sh
cd inventory-service
test -z "$(gofmt -l .)" && go vet ./... && go test -race ./...
helm lint helm --strict -f ../platform/deploy/environments/dev/inventory-service.yaml
```

Dependabot ([.github/dependabot.yml](.github/dependabot.yml)) opens weekly PRs that update the actions, Go modules and Docker base images.
