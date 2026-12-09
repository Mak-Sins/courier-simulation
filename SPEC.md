# Courier Simulator Specification

## Status

Ready for review. This document defines the first implementation scope for the
Go Courier Simulator repository; no application code is included.

## Purpose

The Courier Simulator is a separate Go service that simulates the availability
and delivery activity of the synthetic drivers known to the Delivery Service.
It communicates with Delivery over internal HTTP and never accesses the
Delivery Service's MongoDB directly.

## Responsibilities and boundaries

- Maintain one goroutine per simulated driver.
- Simulate each driver's red/green/yellow state transitions and timers.
- Accept assignment commands from Delivery promptly; run delivery timers in
  the background rather than keeping an HTTP request open.
- Report driver transitions and assignment completion to Delivery using
  idempotent HTTP requests.
- Reconcile active state and deadlines from Delivery after startup or restart.
- Expose health/readiness and Prometheus metrics for this separate runtime.

Delivery remains the authoritative persistent store for drivers and
assignments. The simulator's in-memory goroutines are workers, not an
independent source of truth. This service does not consume order events, choose
drivers, connect to MongoDB, or implement pickup simulation.

## Driver population

The Delivery Service seeds 20 synthetic drivers with stable IDs
`driver-01` through `driver-20`, distributed as evenly as possible across:

- Beograd
- Novi Sad
- Niš
- Kragujevac
- Subotica

Each driver is represented by one long-lived goroutine while the simulator is
running. A single HTTP server handles requests for every driver; do not create
a separate endpoint or listener per driver.

## State machine and timing

The only allowed state transitions are:

```text
RED -> GREEN -> YELLOW -> GREEN
          |
          +-> RED
```

`YELLOW -> RED` is forbidden. `RED` and `YELLOW` drivers are never eligible for
assignment; only `GREEN` drivers can be assigned.

1. On first initialization, every driver starts `RED`. Select an independent
   random delay of 15–60 seconds for each driver, then transition it to
   `GREEN`.
2. Delivery assigns only a `GREEN` driver and changes its authoritative state
   to `YELLOW`. The simulator receives a stable assignment ID and an absolute
   completion deadline. The assigned interval is selected once as a random
   15–40 seconds and is persisted by Delivery.
3. When the assignment deadline expires, the simulator reports completion.
   Delivery records the delivery as complete and changes the driver from
   `YELLOW` to `GREEN`.
4. A driver that has remained `GREEN` without an assignment for 60 seconds
   begins rolling once every five seconds. Each roll is an independent
   integer from 1 through 6. Values 1–5 leave the driver `GREEN`; a 6 changes
   the driver to `RED` for an independently selected 1–2 minutes, after which
   it returns to `GREEN`.
5. A new assignment cancels the driver's idle-green timer and roll schedule.
   The idle period starts over after the driver returns to `GREEN` from
   `YELLOW`.
6. State changes must be reported to Delivery with a stable transition ID and
   occurrence time. Delivery validates and persists legal transitions before
   the simulator treats them as authoritative.

Random durations and rolls are selected once for each transition and are not
rerolled because of an HTTP retry or process restart.

## HTTP behavior

The simulator exposes versioned internal HTTP endpoints. Exact listener and
port values are deployment configuration.

### Assignment acceptance

`POST /internal/v1/assignments` accepts an assignment ID, order ID, driver ID,
and completion deadline from Delivery. It returns `202 Accepted` promptly
after the assignment is recognized and scheduled. It does not wait for the
15–40 second simulation to finish.

Assignment handling is idempotent:

- A repeat with the same assignment ID and equivalent content returns success
  without creating another timer or changing its deadline.
- Reuse of an assignment ID with different content returns `409 Conflict`.
- A completion deadline already in the past is processed once immediately;
  it does not create a fresh timer.

### Completion and state transitions

When a delivery timer expires, the simulator calls
`POST /internal/v1/assignments/{assignmentId}/complete` on Delivery. The
callback includes a stable event/transition ID and completion timestamp.
Duplicate callbacks are safe and must not complete an assignment twice.

For red/green transitions, the simulator calls
`POST /internal/v1/drivers/{driverId}/transitions` on Delivery with a stable
transition ID, the target state, the occurrence time, and the expected prior
state/version. A stale or invalid transition must not overwrite newer
authoritative state. If the transition schedules a later state change, include
that absolute deadline in the transition request.

Before waiting for a red-to-green timer or an idle-green roll, the simulator
persists the selected deadline through
`PUT /internal/v1/drivers/{driverId}/simulation-deadline` on Delivery. The
request includes the expected state version and absolute deadline. An
equivalent retry is idempotent; a stale schedule is rejected.

HTTP clients use finite, configurable connection and response timeouts.
Timeouts are not interpreted as proof that the remote service did not process
the request; retries always reuse the same IDs and payload. The simulator
uses bounded retry/backoff behavior and surfaces exhausted delivery failures
through logs and metrics.

## Restart and recovery

On startup, the simulator requests a snapshot from
`GET /internal/v1/courier/snapshot` on Delivery. The snapshot includes each
driver's current state and state version, any scheduled state-transition
deadline, and active assignment IDs with their persisted completion deadlines.

The simulator then:

- Rebuilds one goroutine per driver from the snapshot.
- Resumes active assignment timers using the remaining time to
  `completionDueAt`.
- Resumes red/green transition timers using their persisted absolute
  deadlines.
- For a newly seeded red driver with no existing deadline, selects and
  persists the initial 15–60 second delay before starting the timer.
- Immediately submits any transition whose deadline has already passed,
  using its stable transition ID so replay is harmless.
- Does not restart a timer with a new random duration merely because the
  simulator process restarted.

If the snapshot request fails, the simulator reports itself not ready and
retries reconciliation with bounded backoff; it must not invent driver or
assignment state while Delivery is unavailable.

## Concurrency and correctness

- Use channels or other explicit synchronization when HTTP handlers deliver
  commands to driver goroutines.
- A driver's goroutine is the simulator's serialized handler for that
  driver's timers and events; shared maps and counters must still be protected
  where accessed concurrently.
- Cancelling or replacing a timer must not allow an expired timer to apply a
  stale state transition.
- Run concurrency tests with Go's race detector.
- Duplicate assignment, completion, and transition requests must not create
  duplicate timers or regress the persisted Delivery state.

## Observability and packaging

- Expose liveness/readiness endpoints. Readiness requires a successful
  Delivery snapshot reconciliation.
- Expose Prometheus metrics for simulator readiness, active driver
  goroutines, state transitions, active assignment timers, HTTP request
  outcomes, callback retries, and simulation durations.
- Keep metric labels bounded; never label metrics with order IDs, driver IDs,
  or assignment IDs.
- Add a Dockerfile and `.dockerignore` in this repository and run as a
  non-root user.
- The platform repository owns Docker Compose integration and the Prometheus
  scrape configuration for this service.

## Acceptance criteria

- Exactly one goroutine is active for each of the 20 seeded drivers after
  successful reconciliation.
- Per-driver initial red delays, yellow delivery durations, idle rolls, and
  red off-duty durations follow the specified ranges and legal transitions.
- A driver never becomes red directly from yellow, and the simulator never
  accepts an assignment for a red or yellow driver.
- The assignment HTTP request returns promptly with `202`; its response does
  not wait for the simulated delivery duration.
- Repeated assignment requests do not create multiple timers or reset a
  persisted deadline. Repeated completion callbacks are harmless.
- After restart, active deadlines resume using their remaining time and
  expired deadlines are applied once without rerolling durations.
- Unavailable Delivery or failed callbacks are visible, bounded, and retried
  idempotently; the simulator does not access MongoDB.
- Concurrency tests pass with the Go race detector.

## Explicitly out of scope

- Driver selection, city matching, delivery persistence, or order-event
  consumption; these belong to Delivery.
- Direct database access.
- Pickup simulation and pickup state such as `isPickedUp` or `pickedUpAt`.
- Real-world dispatching, maps, routing, geolocation, or real driver accounts.
