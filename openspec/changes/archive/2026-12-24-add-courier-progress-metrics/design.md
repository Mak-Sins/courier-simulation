# Design

## Context

The simulator already exports readiness, transition counts, callback durations, retries, and active timer counts through its Prometheus handler. Readiness indicates snapshot reconciliation, not continued progress. See `proposal.md` and the `courier-progress` spec delta.

## Goals / Non-Goals

**Goals:**
- Expose a low-cardinality timestamp for the latest successful driver-state transition or assignment completion.
- Keep “progress” separate from readiness, retries, timer scheduling, and failed callbacks.

**Non-Goals:**
- Add per-driver or per-assignment metric series.
- Decide platform alert thresholds or create the platform dashboard in this repository.

## Decisions

- Add a label-free gauge in Unix seconds and initialize it to zero at process start, meaning no successful progress has yet been observed in this process lifetime.
- Update the gauge only after Delivery accepts a transition or completion and the simulator accepts/records that action. Do not update it for deadline scheduling, retries, errors, stale responses, or readiness reconciliation.
- Keep the existing counters and callback-duration histograms unchanged; the timestamp complements them and lets the platform derive time since progress with `time() - courier_simulator_last_progress_timestamp_seconds`.
- Add focused tests for successful transition/completion updates and for non-updating error/deadline paths. Document the metric's process-lifetime semantics so a restart is not misread as historical progress.

## Risks / Trade-offs

- [Risk] A timestamp reset on restart can look like no historical progress → Pair it with process uptime/readiness and show process restarts in the platform dashboard.
- [Risk] A healthy idle simulator may not transition for a period → Alert only during an explicitly active load test, not during ordinary idle operation.

## Migration Plan

Deploy the metric additively; the existing `/metrics` endpoint and all current series remain compatible. The platform change adds the scrape and load-test-aware visualization/alert. Rollback removes only the new series.
