package delivery

import (
	"testing"
	"time"
)

func TestStableTransitionIDIsDeterministicAndScopedToTransition(t *testing.T) {
	occurredAt := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	first := StableTransitionID("driver-01", DriverStateRed, 3, DriverStateGreen, occurredAt)
	replay := StableTransitionID("driver-01", DriverStateRed, 3, DriverStateGreen, occurredAt)
	subMillisecondReplay := StableTransitionID(
		"driver-01",
		DriverStateRed,
		3,
		DriverStateGreen,
		occurredAt.Add(123*time.Microsecond),
	)
	differentVersion := StableTransitionID("driver-01", DriverStateRed, 4, DriverStateGreen, occurredAt)

	if first != replay {
		t.Errorf("replayed transition ID = %q, want %q", replay, first)
	}
	if first != subMillisecondReplay {
		t.Errorf("same persisted transition ID = %q, want %q", subMillisecondReplay, first)
	}
	if first == differentVersion {
		t.Errorf("different transition versions share ID %q", first)
	}
}

func TestStableCompletionEventIDIsDeterministicAndScopedToAssignment(t *testing.T) {
	first := StableCompletionEventID("assignment-01")
	replay := StableCompletionEventID("assignment-01")
	differentAssignment := StableCompletionEventID("assignment-02")

	if first != replay {
		t.Errorf("replayed completion event ID = %q, want %q", replay, first)
	}
	if first == differentAssignment {
		t.Errorf("different assignments share completion event ID %q", first)
	}
}
