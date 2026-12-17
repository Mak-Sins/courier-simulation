# Design

## Context

Courier Simulator currently runs one worker per driver, simulates RED/GREEN duty-cycle transitions, accepts direct assignments, and completes each assignment with one timer. Delivery owns persisted snapshots and deadlines; the simulator reconciles local workers from that state. See `proposal.md` and `specs/courier-trip-simulation/spec.md`.

## Goals / Non-Goals

**Goals:**
- Keep the existing worker/timer architecture and extend it to offers and staged trips.
- Resume offers and trips from Delivery's authoritative snapshot without a simulator database.
- Make retried offer and progress callbacks deterministic and idempotent.

**Non-Goals:**
- Owning durable driver or delivery records in Courier Simulator.
- Changing the existing RED/GREEN duty-cycle policy or adding map/geocoding support.

## Decisions

- **Extend the existing Delivery client contract.** Add location to driver snapshots and add active offer/trip details, including stage, current location, and persisted deadline. Keep Delivery as the source of truth; the simulator's per-driver workers only manage timers and pending actions.
- **Use an offer endpoint and callback.** Delivery submits an offer with stable `offerId`, order/delivery ID, driver ID, payout, and expiry. The simulator accepts identical duplicate submissions, waits through the five-second decision window, then calls Delivery with `offerId`, acceptance, and response time. Delivery's persisted expiry is authoritative; a response at or before expiry wins, while a later response is stale.
- **Derive the offer outcome deterministically from the stable UUID.** Map a stable hash of each random offer ID to seven acceptance outcomes and three declines. This preserves the fixed 70/30 odds and guarantees a retry or simulator restart cannot reverse an already chosen decision.
- **Represent route execution as deadline-driven stages.** Keep one worker per driver and replace the single completion timer with preparation-wait, travel-edge, pickup, destination-travel, and drop-off timers. Persist the next deadline and current route location through Delivery after every acknowledged action; re-arm from the snapshot after restart.
- **Move along the ring one edge at a time.** Use eight nodes, wrap 8 to 1, and take a shortest path. When both directions are equally short, choose increasing location numbers. Each edge takes 15 seconds; preparation is random 10–20 seconds; pickup and drop-off pauses are five seconds each.
- **Keep RED/GREEN simulation intact.** A transition to GREEN chooses a random location. Every 20 seconds of GREEN time chooses a different location; RED reports no location. YELLOW suspends idle movement and tracks the route's current node. Keep random sources injectable for tests.
- **Treat stale Delivery responses as reconciliation signals.** Retry transport failures with the same IDs and payload. On a stale/conflict response, reload the Delivery snapshot and reconcile the worker instead of applying an optimistic local transition.

## Risks / Trade-offs

- [Risk] Offer expiry and response timers fire at nearly the same instant → Include `respondedAt` and accept only timestamps at or before the persisted expiry; make timeout processing idempotent.
- [Risk] A dropped callback leaves local state behind Delivery → Retry the same callback and reconcile after conflicts; never promote local state without Delivery acknowledgement.
- [Risk] Deterministic outcome mapping is not a cryptographic security mechanism → It is only a simulation of fixed odds; offer security is outside this change.
- [Risk] A route or timer change can accidentally alter idle behavior → Keep existing RED/GREEN machine rules and add focused tests for their unchanged transitions.

## Migration Plan

Deploy Delivery's new internal API and snapshot fields before enabling the simulator's offer/trip handlers. Keep the existing direct-assignment path disabled only after V1 deliveries are drained and both services agree on the new snapshot contract. Enable V3 generation last. For rollback, stop new V3 offers, drain active trips, then restore the prior simulator/Delivery pair; do not roll back one side while the other is processing new callbacks.
