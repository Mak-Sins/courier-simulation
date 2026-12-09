# Design

## Context

The Courier Simulator repository has no application code. The Delivery Service
is a separate Java/Spring Boot application that owns MongoDB driver and
assignment state. See `proposal.md` for motivation and
`specs/courier-simulation/spec.md` for required behavior.

## Goals / Non-Goals

**Goals:**

- Run the 20 synthetic driver simulations independently from Delivery's
  request processing.
- Keep HTTP calls short and safe under timeout/retry ambiguity.
- Reconstruct simulation timers from Delivery's persisted deadlines after
  restart.
- Avoid shared database access and unnecessary periodic polling.

**Non-Goals:**

- Selecting drivers or deciding which order gets an available driver.
- Owning persistent driver or delivery records.
- Consuming order events or communicating directly with Order Services.
- Simulating pickup or real-world routes and driver identity.

## Decisions

### Use one Go process with one goroutine per driver

Run one long-lived goroutine for each of the 20 seeded drivers. Each goroutine
serializes that driver's timers and events; one HTTP server accepts commands
for all drivers. HTTP handlers route commands to driver goroutines through
channels or equivalent synchronization. Do not expose a separate HTTP
listener per driver.

Twenty goroutines are a simple fit for the current simulation. Use Go's race
detector to verify shared state and timer cancellation.

### Keep Delivery authoritative and avoid database polling

The simulator does not connect to MongoDB. Delivery owns driver state,
assignments, state versions, and all transition deadlines. The simulator
requests one snapshot on startup or reconnection, then operates from commands
and local timers. It does not poll Delivery or the database on a fixed
interval.

This keeps ownership clear and prevents the simulator from bypassing Delivery
validation and atomic assignment logic.

### Treat HTTP requests as commands, not long-running work

Delivery sends `POST /internal/v1/assignments` with the stable assignment ID,
order ID, driver ID, and persisted `completionDueAt`. The simulator validates
the request, schedules work, and returns `202 Accepted` promptly. The timer
runs independently and later triggers a completion callback to Delivery.

The assignment duration is chosen once by Delivery and persisted before
dispatch. The simulator never selects a replacement duration for a repeated
assignment. This allows both services to retry safely.

For red/green simulation timers, Go selects the random duration or next roll
time and persists the resulting absolute deadline through Delivery before
waiting. Each state transition includes a stable transition ID and expected
state version. Delivery's response is authoritative; stale versions trigger
reconciliation rather than a new transition.

### Resume from a Delivery snapshot

At startup, call `GET /internal/v1/courier/snapshot`. Do not report ready until
the snapshot has been validated and driver goroutines have been initialized.
The snapshot provides state versions, active assignment deadlines, and
scheduled red/green deadlines.

Calculate timer duration from each absolute deadline and the current time. If
a deadline has passed, submit the corresponding idempotent transition or
completion immediately. Do not reroll a previously selected duration. If the
snapshot is unavailable, remain not ready and retry with bounded backoff.

### Make retries safe and bounded

Use the Go HTTP client with configurable, finite connection and response
timeouts. A timeout does not prove that Delivery did not process a callback,
so retry with the same event, assignment, or transition ID and identical
payload. Duplicate acceptance must not start another goroutine or reset a
deadline.

Use bounded retry/backoff for callbacks and assignment reconciliation. Surface
exhausted failures in logs and metrics; do not treat them as successful
transitions. Exact timeout and retry values remain deployment configuration
and can be tuned without changing the contract.

### Monitor the standalone runtime

Expose liveness/readiness endpoints and a Prometheus scrape endpoint. Readiness
requires a successful Delivery snapshot. Metrics cover readiness, active
driver goroutines, simulation transitions, active assignment timers, HTTP
outcomes, retries, and durations. Labels remain bounded and exclude all
individual IDs.

Build a multi-stage Go container and run the final image as a non-root user.
The platform repository supplies Compose networking and the Prometheus
scrape job.

## Risks / Trade-offs

- **Delivery is unavailable during startup** -> Stay not ready and retry
  reconciliation; do not create local substitute state.
- **A callback times out after Delivery processed it** -> Reuse stable IDs and
  let Delivery handle callbacks idempotently.
- **Timers expire while the simulator is offline** -> Reconcile absolute
  deadlines on restart and submit elapsed work once.
- **One goroutine per driver is not an unlimited simulation model** -> Keep
  the initial population bounded at 20 and measure resource use before
  increasing it.
- **Randomness complicates deterministic tests** -> Inject a clock and random
  source in tests while preserving the specified production ranges.

## Migration Plan

1. Implement against a fake Delivery HTTP server that verifies request,
   retry, deadline, and idempotency behavior.
2. Deploy only after the Delivery Service exposes matching assignment,
   snapshot, state-transition, deadline, and completion endpoints.
3. Add the simulator container and scrape job to platform Compose, then verify
   startup reconciliation and a complete simulated assignment.
4. Roll back by stopping the simulator. Delivery retains assignments and
   deadlines and can reconcile when the simulator is available again.

## Open Questions

- Exact HTTP timeout and retry/backoff defaults can be chosen during
  implementation and load testing; they must remain finite and configurable.
