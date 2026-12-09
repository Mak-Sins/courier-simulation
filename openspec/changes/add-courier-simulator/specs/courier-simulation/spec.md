# Spec Delta

## Purpose

The courier-simulation capability models synthetic driver availability and
delivery progress, coordinating all persisted driver and assignment state
through the Delivery Service's internal HTTP API.

## ADDED Requirements

### Requirement: Simulate the driver state lifecycle
The simulator MUST apply the defined random timing rules and MUST NOT request or report an illegal driver state transition.

#### Scenario: Driver starts for the first time
- **WHEN** a seeded driver has no prior simulation state
- **THEN** the driver remains `RED` for an independently selected 15–60 seconds and then transitions to `GREEN`

#### Scenario: Green driver is assigned
- **WHEN** Delivery accepts an assignment for a `GREEN` driver
- **THEN** the driver becomes `YELLOW` and the assignment runs for its persisted 15–40 second duration

#### Scenario: Yellow assignment completes
- **WHEN** the persisted assignment deadline is reached
- **THEN** the simulator reports completion and Delivery changes the driver from `YELLOW` to `GREEN`

#### Scenario: Green driver remains idle
- **WHEN** a driver has been `GREEN` without assignment for 60 seconds
- **THEN** the simulator rolls an independent value from 1 through 6 every five seconds; values 1–5 keep the driver green and a 6 changes the driver to `RED`

#### Scenario: Green driver goes off duty
- **WHEN** an idle-green roll changes the driver to `RED`
- **THEN** the driver remains red for an independently selected 1–2 minutes and then transitions to `GREEN`

#### Scenario: Yellow driver is due to go red
- **WHEN** a red-state transition is due while the driver is `YELLOW`
- **THEN** the simulator does not transition the driver to `RED`

### Requirement: Accept assignments without waiting for completion
The simulator MUST accept assignment commands from Delivery with a prompt HTTP response and MUST run the simulated assignment independently of the request lifetime.

#### Scenario: New assignment is accepted
- **WHEN** the simulator receives a valid assignment ID, order ID, driver ID, and persisted completion deadline from Delivery
- **THEN** it returns `202 Accepted` promptly and schedules the assignment without holding the HTTP request open until completion

#### Scenario: Same assignment is retried
- **WHEN** the simulator receives the same assignment ID and equivalent content again
- **THEN** it reports acceptance without creating a second timer or resetting the deadline

#### Scenario: Assignment ID is reused with conflicting content
- **WHEN** the simulator receives an existing assignment ID with different order, driver, or deadline data
- **THEN** it returns `409 Conflict` and does not change the active assignment

### Requirement: Report simulation outcomes idempotently
The simulator MUST report completion and driver transitions to Delivery using stable identifiers so retries cannot duplicate or regress state.

#### Scenario: Assignment timer expires
- **WHEN** an active assignment reaches its persisted completion deadline
- **THEN** the simulator reports the assignment ID and completion timestamp to Delivery

#### Scenario: Completion callback is retried
- **WHEN** Delivery does not respond before the simulator's configured HTTP timeout
- **THEN** the simulator retries the callback with the same assignment and event IDs

#### Scenario: State transition is reported
- **WHEN** a driver becomes `GREEN` or `RED` according to the simulation rules
- **THEN** the simulator reports the target state, transition ID, occurrence time, and expected state version to Delivery

#### Scenario: Delivery rejects a stale transition
- **WHEN** Delivery indicates that the transition's expected state version is stale
- **THEN** the simulator reconciles the driver's state from Delivery and does not retry the stale transition as a new transition

### Requirement: Resume simulation after restart
The simulator MUST reconstruct driver and assignment timers from persisted Delivery state instead of resetting existing drivers or rerolling active timers.

#### Scenario: Simulator starts with Delivery available
- **WHEN** the simulator starts or reconnects successfully
- **THEN** it obtains a snapshot containing driver states, state versions, scheduled transition deadlines, and active assignment deadlines before reporting readiness

#### Scenario: Active assignment has time remaining
- **WHEN** the snapshot contains an active assignment with a future completion deadline
- **THEN** the simulator resumes the remaining time without changing the deadline

#### Scenario: Persisted deadline has passed
- **WHEN** the snapshot contains a deadline that has already passed
- **THEN** the simulator submits the corresponding transition or completion once using its stable ID

#### Scenario: Delivery is unavailable during startup
- **WHEN** the simulator cannot obtain its initial snapshot
- **THEN** it remains not ready and does not invent driver or assignment state

### Requirement: Expose simulator health and metrics
The simulator MUST expose health/readiness and Prometheus metrics suitable for monitoring without unbounded identifier labels.

#### Scenario: Simulator has reconciled its state
- **WHEN** the simulator has successfully reconciled with Delivery
- **THEN** its readiness endpoint reports ready and its Prometheus endpoint exposes simulation and HTTP outcome metrics

#### Scenario: Simulator has not reconciled
- **WHEN** the simulator cannot obtain the required Delivery snapshot
- **THEN** its readiness endpoint reports not ready
