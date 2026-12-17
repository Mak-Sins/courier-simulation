# Spec Delta

## Purpose

Simulates courier availability, offer decisions, and delivery journeys on an eight-location ring while keeping Delivery Service authoritative for persisted state.

## ADDED Requirements

### Requirement: Driver locations follow their simulated state
The simulator MUST expose no location for RED drivers, a valid ring location for GREEN drivers, and the current route location for YELLOW drivers.

#### Scenario: Driver becomes GREEN
- **WHEN** a RED driver transitions to GREEN
- **THEN** the simulator selects a random location from 1 through 8 and reports it to Delivery

#### Scenario: GREEN driver changes location
- **WHEN** a driver remains GREEN for 20 seconds
- **THEN** the simulator moves the driver to a different random location without requiring adjacent movement

#### Scenario: Driver becomes RED
- **WHEN** a driver transitions to RED
- **THEN** the simulator reports no location for that driver

### Requirement: Offer decisions use a fixed acceptance probability
For each valid offer, the simulator MUST wait within the five-second offer window and produce an independent 70 percent acceptance or 30 percent decline outcome.

#### Scenario: Offer is accepted
- **WHEN** the simulated outcome is acceptance
- **THEN** the simulator reports acceptance using the same stable offer ID

#### Scenario: Offer is declined
- **WHEN** the simulated outcome is decline
- **THEN** the simulator reports decline using the same stable offer ID without a decline reason

#### Scenario: Offer is retried
- **WHEN** the simulator receives the same offer ID and identical offer details again
- **THEN** it reuses the same decision and does not create a second offer outcome

### Requirement: Accepted deliveries follow the simulated route
After an offer is accepted, the simulator MUST keep the driver YELLOW and execute the delivery journey using the ring's shortest path and the defined stage durations.

#### Scenario: Preparation and restaurant travel
- **WHEN** an accepted courier begins a delivery
- **THEN** the courier waits at the current location for a random 10 to 20 seconds and then travels to location 3 at 15 seconds per ring edge

#### Scenario: Equal-length routes are deterministic
- **WHEN** two directions around the ring have equal length
- **THEN** the simulator chooses the increasing-location direction, wrapping from 8 to 1

#### Scenario: Restaurant pickup completes
- **WHEN** the courier reaches location 3
- **THEN** the simulator waits five seconds for pickup before reporting OUT_FOR_DELIVERY

#### Scenario: Delivery destination is reached
- **WHEN** the courier travels from location 3 to the destination
- **THEN** the simulator reports NEAR_DESTINATION upon reaching one edge from the destination and DELIVERED upon arrival

#### Scenario: Drop-off pause completes
- **WHEN** the courier reaches the destination
- **THEN** the driver remains YELLOW for five seconds, then becomes GREEN at that location

### Requirement: Simulated actions reconcile with Delivery state
The simulator MUST use Delivery's persisted snapshots and deadlines as authoritative state and MUST retry or reconcile idempotent callbacks after transient failures or restarts.

#### Scenario: Simulator restarts during an offer or trip
- **WHEN** the simulator restarts while an offer or delivery stage is active
- **THEN** it restores the same IDs, location, stage, and deadline from Delivery's snapshot without duplicating a completed action

#### Scenario: Delivery rejects a stale callback
- **WHEN** Delivery reports that an offer response or trip update is stale
- **THEN** the simulator reconciles the driver's runtime from the authoritative Delivery snapshot

#### Scenario: Existing RED/GREEN duty-cycle action occurs
- **WHEN** an idle driver's existing duty-cycle deadline is reached
- **THEN** the simulator preserves the current RED/GREEN transition behavior
