# Spec Delta

## Purpose

Defines an observable signal for successful Courier Simulator progress so monitoring can distinguish a reconciled-but-stalled simulator from one continuing to advance driver and delivery state.

## ADDED Requirements

### Requirement: Expose the time of the latest successful progress
The simulator SHALL expose `courier_simulator_last_progress_timestamp_seconds` as a label-free Prometheus gauge, initialized to zero and updated when a driver-state transition or assignment-completion callback succeeds.

#### Scenario: A state transition or completion succeeds
- **WHEN** Delivery accepts a driver-state transition or assignment completion and the simulator confirms the action
- **THEN** the gauge is updated to the current Unix timestamp

#### Scenario: A callback fails or only schedules a deadline
- **WHEN** a callback fails, is rejected as stale, or only schedules a future deadline
- **THEN** the gauge is not updated

### Requirement: Preserve bounded progress metric dimensions
Progress measurements SHALL NOT use driver IDs, assignment IDs, order IDs, or other per-entity values as metric labels.

#### Scenario: Many drivers make progress
- **WHEN** successful progress is recorded for different drivers or assignments
- **THEN** they update the same progress timestamp series rather than creating entity-specific series
