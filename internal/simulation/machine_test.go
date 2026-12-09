package simulation

import (
	"fmt"
	"testing"
	"time"

	"github.com/Mak-Sins/courier-simulation/internal/delivery"
)

func TestInitialRedDelayUsesInclusiveBoundsAndPersistsOneSelection(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 123456789, time.UTC)
	tests := []struct {
		name        string
		randomValue int
		wantDelay   time.Duration
	}{
		{name: "minimum", randomValue: 0, wantDelay: 15 * time.Second},
		{name: "maximum", randomValue: 45, wantDelay: 60 * time.Second},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			clock := &fakeClock{now: now}
			random := &sequenceRandom{values: []int{test.randomValue}}
			machine := newTestMachine(t, delivery.DriverStateRed, 2, time.Time{}, nil, random, clock)

			action, ok, err := machine.NextAction()
			if err != nil {
				t.Fatalf("NextAction() error = %v", err)
			}
			if !ok || action.Deadline == nil || action.Transition != nil {
				t.Fatalf("initial action = %+v, active = %t; want deadline action", action, ok)
			}
			wantDeadline := now.Add(test.wantDelay).Truncate(time.Millisecond)
			if action.Deadline.Deadline != wantDeadline {
				t.Errorf("initial deadline = %s, want %s", action.Deadline.Deadline, wantDeadline)
			}
			if got := action.Deadline.ExpectedStateVersion; got != 2 {
				t.Errorf("deadline state version = %d, want 2", got)
			}

			replayed, replayedOK, err := machine.NextAction()
			if err != nil {
				t.Fatalf("replayed NextAction() error = %v", err)
			}
			if !replayedOK || replayed.Deadline == nil || *replayed.Deadline != *action.Deadline {
				t.Errorf("replayed action = %+v, want the same pending deadline", replayed)
			}
			if random.calls != 1 || random.bounds[0] != 46 {
				t.Errorf("random calls/bounds = %d/%v, want one call with bound 46", random.calls, random.bounds)
			}

			if err := machine.Confirm(); err != nil {
				t.Fatalf("Confirm() error = %v", err)
			}
			if got, ok := machine.NextDeadline(); !ok || !got.Equal(wantDeadline) {
				t.Errorf("confirmed deadline = %s, present = %t; want %s", got, ok, wantDeadline)
			}
		})
	}
}

func TestGreenDriverWaitsSixtySecondsThenRollsEveryFiveSeconds(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	clock := &fakeClock{now: now}
	random := &sequenceRandom{values: []int{0, 4}}
	machine := newTestMachine(t, delivery.DriverStateGreen, 5, now, nil, random, clock)

	initial, ok, err := machine.NextAction()
	if err != nil {
		t.Fatalf("initial NextAction() error = %v", err)
	}
	if !ok || initial.Deadline == nil {
		t.Fatalf("initial action = %+v, active = %t; want 60-second idle deadline", initial, ok)
	}
	if want := now.Add(60 * time.Second); !initial.Deadline.Deadline.Equal(want) {
		t.Errorf("idle deadline = %s, want %s", initial.Deadline.Deadline, want)
	}
	if random.calls != 0 {
		t.Fatalf("random calls before idle threshold = %d, want 0", random.calls)
	}
	if err := machine.Confirm(); err != nil {
		t.Fatalf("confirm initial idle deadline: %v", err)
	}

	clock.Set(now.Add(59 * time.Second))
	if action, active, err := machine.NextAction(); err != nil || active {
		t.Fatalf("action before idle threshold = %+v, active = %t, error = %v; want no action",
			action, active, err)
	}
	if random.calls != 0 {
		t.Fatalf("random calls before 60 seconds = %d, want 0", random.calls)
	}

	clock.Set(now.Add(60 * time.Second))
	firstRoll, active, err := machine.NextAction()
	if err != nil {
		t.Fatalf("first roll NextAction() error = %v", err)
	}
	if !active || firstRoll.Deadline == nil {
		t.Fatalf("first roll action = %+v, active = %t; want next deadline", firstRoll, active)
	}
	if want := now.Add(65 * time.Second); !firstRoll.Deadline.Deadline.Equal(want) {
		t.Errorf("deadline after first roll = %s, want %s", firstRoll.Deadline.Deadline, want)
	}
	if err := machine.Confirm(); err != nil {
		t.Fatalf("confirm first roll: %v", err)
	}

	clock.Set(now.Add(64 * time.Second))
	if action, active, err := machine.NextAction(); err != nil || active {
		t.Fatalf("action before next roll = %+v, active = %t, error = %v; want no action",
			action, active, err)
	}
	clock.Set(now.Add(65 * time.Second))
	secondRoll, active, err := machine.NextAction()
	if err != nil {
		t.Fatalf("second roll NextAction() error = %v", err)
	}
	if !active || secondRoll.Deadline == nil {
		t.Fatalf("second roll action = %+v, active = %t; want next deadline", secondRoll, active)
	}
	if want := now.Add(70 * time.Second); !secondRoll.Deadline.Deadline.Equal(want) {
		t.Errorf("deadline after second roll = %s, want %s", secondRoll.Deadline.Deadline, want)
	}
	if random.calls != 2 || random.bounds[0] != 6 || random.bounds[1] != 6 {
		t.Errorf("random calls/bounds = %d/%v, want two rolls with bound 6", random.calls, random.bounds)
	}
	if snapshot := machine.Snapshot(); snapshot.State != delivery.DriverStateGreen || snapshot.StateVersion != 5 {
		t.Errorf("snapshot after non-red rolls = %+v, want GREEN/version 5", snapshot)
	}
}

func TestGreenRollsOneThroughFiveStayGreenAndRollSixGoesRed(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	for roll := 1; roll <= 6; roll++ {
		t.Run(fmt.Sprintf("roll_%d", roll), func(t *testing.T) {
			deadline := now
			changedAt := now.Add(-90 * time.Second)
			values := []int{roll - 1}
			if roll == 6 {
				values = append(values, 0)
			}
			random := &sequenceRandom{values: values}
			machine := newTestMachine(t, delivery.DriverStateGreen, 8, changedAt, &deadline, random, &fakeClock{now: now})

			action, active, err := machine.NextAction()
			if err != nil {
				t.Fatalf("NextAction() error = %v", err)
			}
			if !active {
				t.Fatal("NextAction() returned no action for an elapsed green roll")
			}

			if roll <= 5 {
				if action.Deadline == nil || action.Transition != nil {
					t.Fatalf("roll %d action = %+v; want a roll deadline", roll, action)
				}
				if want := now.Add(5 * time.Second); !action.Deadline.Deadline.Equal(want) {
					t.Errorf("roll %d next deadline = %s, want %s", roll, action.Deadline.Deadline, want)
				}
				if err := machine.Confirm(); err != nil {
					t.Fatalf("confirm roll deadline: %v", err)
				}
				if snapshot := machine.Snapshot(); snapshot.State != delivery.DriverStateGreen || snapshot.StateVersion != 8 {
					t.Errorf("snapshot after roll %d = %+v, want GREEN/version 8", roll, snapshot)
				}
			} else {
				if action.Transition == nil || action.Deadline != nil {
					t.Fatalf("roll six action = %+v; want GREEN-to-RED transition", action)
				}
				transition := action.Transition
				if transition.ExpectedState != delivery.DriverStateGreen ||
					transition.TargetState != delivery.DriverStateRed ||
					transition.ExpectedStateVersion != 8 {
					t.Errorf("roll six transition = %+v, want GREEN-to-RED/version 8", transition)
				}
				if transition.NextTransitionAt == nil || !transition.NextTransitionAt.Equal(now.Add(time.Minute)) {
					t.Errorf("red off-duty deadline = %v, want %s", transition.NextTransitionAt, now.Add(time.Minute))
				}
				if err := machine.Confirm(); err != nil {
					t.Fatalf("confirm GREEN-to-RED transition: %v", err)
				}
				if snapshot := machine.Snapshot(); snapshot.State != delivery.DriverStateRed || snapshot.StateVersion != 9 {
					t.Errorf("snapshot after roll six = %+v, want RED/version 9", snapshot)
				}
			}
		})
	}
}

func TestRedOffDutyDurationUsesInclusiveOneToTwoMinuteBounds(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name        string
		randomValue int
		wantDelay   time.Duration
	}{
		{name: "minimum", randomValue: 0, wantDelay: time.Minute},
		{name: "maximum", randomValue: 60, wantDelay: 2 * time.Minute},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			deadline := now
			random := &sequenceRandom{values: []int{5, test.randomValue}}
			machine := newTestMachine(
				t,
				delivery.DriverStateGreen,
				1,
				now.Add(-90*time.Second),
				&deadline,
				random,
				&fakeClock{now: now},
			)

			action, active, err := machine.NextAction()
			if err != nil {
				t.Fatalf("NextAction() error = %v", err)
			}
			if !active || action.Transition == nil || action.Transition.NextTransitionAt == nil {
				t.Fatalf("roll-six action = %+v, active = %t; want RED transition with deadline", action, active)
			}
			if want := now.Add(test.wantDelay); !action.Transition.NextTransitionAt.Equal(want) {
				t.Errorf("off-duty deadline = %s, want %s", action.Transition.NextTransitionAt, want)
			}
			if random.calls != 2 || random.bounds[0] != 6 || random.bounds[1] != 61 {
				t.Errorf("random calls/bounds = %d/%v, want roll bound 6 and duration bound 61",
					random.calls, random.bounds)
			}
		})
	}
}

func TestRedDriverReturnsGreenAfterDeadlineAndStartsIdlePeriod(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	deadline := now.Add(-time.Second)
	machine := newTestMachine(
		t,
		delivery.DriverStateRed,
		12,
		now.Add(-time.Minute),
		&deadline,
		&sequenceRandom{},
		&fakeClock{now: now},
	)

	action, active, err := machine.NextAction()
	if err != nil {
		t.Fatalf("NextAction() error = %v", err)
	}
	if !active || action.Transition == nil {
		t.Fatalf("action = %+v, active = %t; want RED-to-GREEN transition", action, active)
	}
	transition := action.Transition
	if transition.ExpectedState != delivery.DriverStateRed ||
		transition.TargetState != delivery.DriverStateGreen ||
		transition.ExpectedStateVersion != 12 ||
		!transition.OccurredAt.Equal(deadline) {
		t.Errorf("transition = %+v, want RED-to-GREEN at persisted deadline", transition)
	}
	if transition.NextTransitionAt == nil || !transition.NextTransitionAt.Equal(deadline.Add(60*time.Second)) {
		t.Errorf("green idle deadline = %v, want %s", transition.NextTransitionAt, deadline.Add(60*time.Second))
	}
	if err := machine.Confirm(); err != nil {
		t.Fatalf("Confirm() error = %v", err)
	}
	snapshot := machine.Snapshot()
	if snapshot.State != delivery.DriverStateGreen || snapshot.StateVersion != 13 {
		t.Errorf("snapshot after transition = %+v, want GREEN/version 13", snapshot)
	}
}

func TestYellowDriverNeverPlansRedTransition(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	expiredAssignmentDeadline := now.Add(-time.Minute)
	assignmentID := "assignment-yellow"
	random := &sequenceRandom{values: []int{5, 60}}
	machine, err := NewMachine(delivery.DriverSnapshot{
		DriverID:           "driver-01",
		State:              delivery.DriverStateYellow,
		StateVersion:       7,
		StateChangedAt:     now.Add(-2 * time.Minute),
		NextTransitionAt:   &expiredAssignmentDeadline,
		ActiveAssignmentID: &assignmentID,
	}, &fakeClock{now: now}, random)
	if err != nil {
		t.Fatalf("NewMachine(): %v", err)
	}

	action, active, err := machine.NextAction()
	if err != nil {
		t.Fatalf("NextAction() error = %v", err)
	}
	if active || action.Transition != nil || action.Deadline != nil {
		t.Errorf("yellow action = %+v, active = %t; want no driver transition", action, active)
	}
	if random.calls != 0 {
		t.Errorf("random calls for YELLOW driver = %d, want 0", random.calls)
	}
	if got := machine.Snapshot().State; got != delivery.DriverStateYellow {
		t.Errorf("state = %s, want YELLOW", got)
	}
}

type fakeClock struct {
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	return c.now
}

func (c *fakeClock) Set(now time.Time) {
	c.now = now
}

type sequenceRandom struct {
	values []int
	bounds []int
	calls  int
}

func (r *sequenceRandom) Intn(limit int) int {
	r.bounds = append(r.bounds, limit)
	if r.calls >= len(r.values) {
		r.calls++
		return -1
	}
	value := r.values[r.calls]
	r.calls++
	return value
}

func newTestMachine(
	t *testing.T,
	state delivery.DriverState,
	version int64,
	stateChangedAt time.Time,
	nextTransitionAt *time.Time,
	random RandomSource,
	clock Clock,
) *Machine {
	t.Helper()
	machine, err := NewMachine(delivery.DriverSnapshot{
		DriverID:         "driver-01",
		State:            state,
		StateVersion:     version,
		StateChangedAt:   stateChangedAt,
		NextTransitionAt: nextTransitionAt,
	}, clock, random)
	if err != nil {
		t.Fatalf("NewMachine(): %v", err)
	}
	return machine
}
