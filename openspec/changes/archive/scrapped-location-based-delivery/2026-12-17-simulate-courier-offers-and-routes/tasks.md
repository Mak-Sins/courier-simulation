# Tasks

## 1. Delivery API and Runtime State

- [ ] 1.1 Extend Delivery client/server DTOs and snapshots for simulated location, offers, and trip stages; add HTTP contract tests for valid, duplicate, malformed, and stale requests and run the focused `httpserver` and `delivery` Go tests.

## 2. Locations and Offer Simulation

- [ ] 2.1 Add location assignment and 20-second GREEN movement while keeping RED locationless and preserving existing duty-cycle rules; verify movement bounds and non-repeat behavior with deterministic machine tests.
- [ ] 2.2 Simulate the five-second 70/30 offer decision from stable offer IDs and retry callbacks idempotently; test duplicate submissions, stable outcomes, and the fixed acceptance distribution.

## 3. Staged Delivery Journey

- [ ] 3.1 Replace single assignment completion timing with preparation, per-edge travel, pickup, destination, and drop-off stages; test route wrapping, equal-length direction, durations, status callbacks, and driver release.
- [ ] 3.2 Restore active offers and trip deadlines from Delivery snapshots and reconcile stale callbacks; run the full `go test ./...` suite to verify restart and existing RED/GREEN behavior.
