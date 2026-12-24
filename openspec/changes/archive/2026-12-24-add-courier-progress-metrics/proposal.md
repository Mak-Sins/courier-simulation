# Proposal

## Why

Courier readiness currently confirms successful reconciliation with Delivery but does not show whether the simulator continues to make progress. A last-successful-progress signal will let the load-test dashboard distinguish a ready, advancing simulator from one that has stalled.

## What Changes

- Expose a bounded Prometheus metric recording the time of the latest successful driver-state transition or assignment-completion callback.
- Define progress using successful state-changing or completion outcomes, not readiness, timer creation, or failed callbacks.
- Document how the progress signal complements existing transition, retry, callback-duration, and active-timer metrics.

## Capabilities

### New Capabilities
- `courier-progress`: Defines observable successful simulator progress for monitoring and stalled-work detection.

### Modified Capabilities
- None.

## Impact

Affected the Go simulator's Delivery callback instrumentation, Prometheus metrics, tests, and README. The platform repository will separately scrape and visualize the signal and define load-test-specific no-progress detection.
