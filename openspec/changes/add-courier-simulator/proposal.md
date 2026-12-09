# Proposal

## Why

The Delivery Service needs a controlled way to simulate driver availability
and delivery progress without owning simulation timers or relying on database
polling. A separate Go service keeps that behavior independently deployable and
lets the Delivery Service coordinate drivers through short HTTP requests.

## What Changes

- Add a Go Courier Simulator with one goroutine per synthetic driver and one
  shared HTTP server.
- Simulate red/green/yellow driver states using the agreed randomized timing
  rules, and report state changes and assignment completion to Delivery over
  HTTP.
- Make assignment requests idempotent and recover active timers from
  deadlines persisted by Delivery after simulator restart.
- Add health/readiness endpoints, Prometheus metrics, a Dockerfile, and
  `.dockerignore`.

## Capabilities

### New Capabilities

- `courier-simulation`: Simulate driver state transitions and active delivery
  timers, with reliable coordination and recovery through the Delivery
  Service's HTTP API.

### Modified Capabilities

None.

## Impact

- New Go application and versioned internal HTTP client/server contracts in
  this repository.
- Depends on the Delivery Service's assignment, state-transition, deadline,
  completion, and snapshot APIs.
- Requires platform Compose and Prometheus scrape configuration in the
  platform repository.
- Does not consume order events, access MongoDB, select drivers, or implement
  pickup simulation.
