# Courier Simulator

A standalone Go service that simulates courier availability and active assignments.
It reconciles persisted state with Delivery over HTTP and exposes health and
Prometheus endpoints.

## Run locally

```bash
go test ./...
go run ./cmd/courier-simulator
```

The service listens on `COURIER_LISTEN_ADDRESS` (default `:8090`) and calls
Delivery at `DELIVERY_BASE_URL` (default `http://localhost:8080`).

## Configuration

| Variable | Default | Purpose |
|---|---|---|
| `COURIER_LISTEN_ADDRESS` | `:8090` | HTTP listen address |
| `DELIVERY_BASE_URL` | `http://localhost:8080` | Delivery base URL |
| `DELIVERY_CONNECT_TIMEOUT` | `2s` | Delivery connection timeout |
| `DELIVERY_RESPONSE_TIMEOUT` | `5s` | Delivery response timeout |
| `DELIVERY_RETRY_MAX_ATTEMPTS` | `5` | Maximum Delivery callback attempts |
| `DELIVERY_RETRY_INITIAL_BACKOFF` | `1s` | Initial retry backoff |
| `DELIVERY_RETRY_MAX_BACKOFF` | `30s` | Maximum retry backoff |

## Endpoints

- `GET /health/live`
- `GET /health/ready`
- `POST /internal/v1/assignments`
- `GET /metrics`

## Docker

```bash
docker build -t courier-simulator .
docker run --rm -p 8090:8090 \
  -e DELIVERY_BASE_URL=http://host.docker.internal:8080 \
  courier-simulator
```

The image runs as a non-root `courier` user and includes a Docker health check
against `/health/live`.

## Verification

- Normal tests: `go test ./...`
- Static analysis: `go vet ./...`
- Race detector: `go test -race ./...`
- Docker race verification: `docker run --rm -v \"${PWD}:/src\" -w /src golang:1.26 go test -race -timeout=5m ./...`

The native Windows race run can remain blocked by an incompatible 32-bit
MinGW `cc1.exe`; the Linux Go container race run passes.
