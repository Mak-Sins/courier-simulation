# Tasks

## 1. Go service foundation

- [ ] 1.1 Create the Go module and HTTP service skeleton with configurable Delivery URL, listen address, timeouts, and retry settings; verify `go test ./...` and the health endpoint pass.
- [ ] 1.2 Add readiness state and a shared internal HTTP server; verify readiness stays false until a valid Delivery snapshot is loaded.

## 2. Delivery API client and recovery

- [ ] 2.1 Implement typed Delivery snapshot, assignment, transition, deadline, and completion requests; verify contract tests cover paths, payloads, response codes, and timeout behavior against a fake Delivery server.
- [ ] 2.2 Reconcile driver states, versions, and deadlines from the startup snapshot; verify tests restore active timers with remaining time and submit elapsed work once.
- [ ] 2.3 Implement stable transition/event IDs and bounded idempotent callback retries; verify timeouts and duplicate responses reuse identical IDs and payloads.

## 3. Driver simulation and assignment handling

- [ ] 3.1 Implement the per-driver state machine and timing rules using injectable clock and random sources; verify tests cover inclusive timing bounds, the 60-second idle threshold, five-second rolls, legal transitions, and no `YELLOW -> RED`.
- [ ] 3.2 Implement one goroutine per driver with synchronized assignment and timer commands; verify duplicate assignment requests do not start extra work or reset deadlines.
- [ ] 3.3 Implement prompt `202 Accepted` assignment handling and completion callbacks; verify HTTP responses do not wait for the simulated duration and completion retries are harmless.
- [ ] 3.4 Persist selected red/green deadlines through Delivery before starting local timers; verify restart tests resume those deadlines without rerolling.

## 4. Operations and packaging

- [ ] 4.1 Add Prometheus metrics for readiness, active driver goroutines, transitions, assignment timers, HTTP outcomes, retries, and durations; verify the scrape endpoint exposes bounded labels without individual IDs.
- [ ] 4.2 Run the full Go test suite with the race detector and document the result; verify `go test -race ./...` passes.
- [ ] 4.3 Add a multi-stage Go Dockerfile and `.dockerignore`, plus configuration and run documentation; verify the image builds, runs as non-root, and passes its health check.

## Workflow follow-up

- Verify the simulator HTTP contract against the implemented Delivery Service API before enabling the integration.
- Add the Courier Simulator container and Prometheus scrape job to platform Compose and run an end-to-end simulated delivery.
