# Proposal

## Why

Courier Simulator currently accepts a direct assignment and completes it after one timer. The new Delivery flow needs simulated driver locations, offer decisions, and a multi-stage route that can be reconciled after restarts.

## What Changes

- Keep RED drivers locationless and give GREEN drivers a random location on the eight-location ring, changing it every 20 seconds.
- Simulate each five-second offer with a fixed 70% acceptance chance and 30% decline chance.
- On acceptance, simulate preparation wait, travel to restaurant location 3, pickup, travel to the customer, and drop-off using persisted Delivery deadlines.
- Report idempotent offer and trip outcomes to Delivery; retain the existing RED/GREEN duty-cycle behavior.

## Capabilities

### New Capabilities

- `courier-trip-simulation`: simulate courier offers, locations, and staged delivery journeys.

### Modified Capabilities

None.

## Impact

Courier simulation state machine, per-driver workers, Delivery HTTP client/server contracts, snapshot reconciliation, and Go tests. Delivery Service remains the authority for persisted driver and delivery state.
