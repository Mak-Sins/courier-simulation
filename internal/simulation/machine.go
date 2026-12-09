package simulation

import (
	"errors"
	"fmt"
	"math/rand"
	"time"

	"github.com/Mak-Sins/courier-simulation/internal/delivery"
)

type Clock interface {
	Now() time.Time
}

type RandomSource interface {
	Intn(int) int
}

type Action struct {
	Deadline   *delivery.DeadlineRequest
	Transition *delivery.TransitionRequest
}

type Machine struct {
	snapshot delivery.DriverSnapshot
	clock    Clock
	random   RandomSource
	pending  *Action
}

type realClock struct{}

func (realClock) Now() time.Time {
	return time.Now()
}

type defaultRandom struct{}

func (defaultRandom) Intn(limit int) int {
	return rand.Intn(limit)
}

func NewMachine(snapshot delivery.DriverSnapshot, clock Clock, random RandomSource) (*Machine, error) {
	if snapshot.DriverID == "" {
		return nil, errors.New("driver ID is required")
	}
	if snapshot.StateVersion < 0 {
		return nil, errors.New("driver state version must not be negative")
	}
	if !validState(snapshot.State) {
		return nil, fmt.Errorf("invalid driver state %q", snapshot.State)
	}
	if clock == nil {
		clock = realClock{}
	}
	if random == nil {
		random = defaultRandom{}
	}
	if snapshot.State == delivery.DriverStateGreen && snapshot.StateChangedAt.IsZero() {
		return nil, errors.New("green driver must have a state changed time")
	}
	if snapshot.State == delivery.DriverStateYellow &&
		(snapshot.ActiveAssignmentID == nil || *snapshot.ActiveAssignmentID == "") {
		return nil, errors.New("yellow driver must have an active assignment ID")
	}
	if snapshot.State != delivery.DriverStateYellow && snapshot.ActiveAssignmentID != nil {
		return nil, errors.New("only a yellow driver may have an active assignment ID")
	}

	snapshot = cloneSnapshot(snapshot)
	return &Machine{
		snapshot: snapshot,
		clock:    clock,
		random:   random,
	}, nil
}

func (m *Machine) NextAction() (Action, bool, error) {
	if m.pending != nil {
		return cloneAction(*m.pending), true, nil
	}
	if m.snapshot.State == delivery.DriverStateYellow {
		return Action{}, false, nil
	}

	if m.snapshot.NextTransitionAt == nil {
		return m.scheduleInitialDeadline()
	}

	deadline := *m.snapshot.NextTransitionAt
	if m.clock.Now().Before(deadline) {
		return Action{}, false, nil
	}

	switch m.snapshot.State {
	case delivery.DriverStateRed:
		return m.planTransition(delivery.DriverStateGreen, deadline, deadline.Add(60*time.Second))
	case delivery.DriverStateGreen:
		return m.planGreenRoll(deadline)
	default:
		return Action{}, false, fmt.Errorf("unsupported driver state %q", m.snapshot.State)
	}
}

func (m *Machine) Confirm() error {
	if m.pending == nil {
		return errors.New("there is no pending driver action to confirm")
	}
	action := *m.pending
	if action.Deadline != nil && action.Transition == nil {
		deadline := action.Deadline.Deadline
		m.snapshot.NextTransitionAt = &deadline
		m.pending = nil
		return nil
	}
	if action.Transition == nil || action.Deadline != nil {
		return errors.New("pending driver action must contain exactly one action")
	}

	transition := action.Transition
	if transition.ExpectedState != m.snapshot.State ||
		transition.ExpectedStateVersion != m.snapshot.StateVersion {
		return errors.New("pending transition no longer matches the driver state")
	}
	m.snapshot.State = transition.TargetState
	m.snapshot.StateVersion++
	m.snapshot.StateChangedAt = transition.OccurredAt
	if transition.NextTransitionAt == nil {
		m.snapshot.NextTransitionAt = nil
	} else {
		nextTransitionAt := *transition.NextTransitionAt
		m.snapshot.NextTransitionAt = &nextTransitionAt
	}
	m.pending = nil
	return nil
}

func (m *Machine) Snapshot() delivery.DriverSnapshot {
	return cloneSnapshot(m.snapshot)
}

func (m *Machine) NextDeadline() (time.Time, bool) {
	if m.snapshot.State == delivery.DriverStateYellow {
		return time.Time{}, false
	}
	if m.pending != nil {
		if m.pending.Deadline != nil {
			return m.pending.Deadline.Deadline, true
		}
		if m.pending.Transition != nil && m.pending.Transition.NextTransitionAt != nil {
			return *m.pending.Transition.NextTransitionAt, true
		}
	}
	if m.snapshot.NextTransitionAt == nil {
		return time.Time{}, false
	}
	return *m.snapshot.NextTransitionAt, true
}

func (m *Machine) scheduleInitialDeadline() (Action, bool, error) {
	now := m.clock.Now()
	var deadline time.Time
	switch m.snapshot.State {
	case delivery.DriverStateRed:
		delay, err := m.randomDuration(15, 60)
		if err != nil {
			return Action{}, false, err
		}
		deadline = now.Add(delay)
	case delivery.DriverStateGreen:
		deadline = m.snapshot.StateChangedAt.Add(60 * time.Second)
	default:
		return Action{}, false, fmt.Errorf("cannot schedule a driver in state %q", m.snapshot.State)
	}
	return m.planDeadline(deadline), true, nil
}

func (m *Machine) planGreenRoll(rollAt time.Time) (Action, bool, error) {
	roll := m.random.Intn(6)
	if roll < 0 || roll >= 6 {
		return Action{}, false, fmt.Errorf("random source returned %d for a six-sided roll", roll)
	}
	if roll < 5 {
		return m.planDeadline(rollAt.Add(5 * time.Second)), true, nil
	}
	offDutyDuration, err := m.randomDuration(60, 120)
	if err != nil {
		return Action{}, false, err
	}
	return m.planTransition(delivery.DriverStateRed, rollAt, rollAt.Add(offDutyDuration))
}

func (m *Machine) planTransition(target delivery.DriverState, occurredAt, nextTransitionAt time.Time) (Action, bool, error) {
	expectedState := m.snapshot.State
	if !allowedTransition(expectedState, target) {
		return Action{}, false, fmt.Errorf("illegal driver transition %s -> %s", expectedState, target)
	}
	occurredAt = occurredAt.Truncate(time.Millisecond)
	nextTransitionAt = nextTransitionAt.Truncate(time.Millisecond)
	request := delivery.TransitionRequest{
		TransitionID: delivery.StableTransitionID(
			m.snapshot.DriverID,
			expectedState,
			m.snapshot.StateVersion,
			target,
			occurredAt,
		),
		ExpectedState:        expectedState,
		ExpectedStateVersion: m.snapshot.StateVersion,
		TargetState:          target,
		OccurredAt:           occurredAt,
		NextTransitionAt:     &nextTransitionAt,
	}
	action := Action{Transition: &request}
	m.pending = &action
	return cloneAction(action), true, nil
}

func (m *Machine) planDeadline(deadline time.Time) Action {
	request := delivery.DeadlineRequest{
		ExpectedStateVersion: m.snapshot.StateVersion,
		Deadline:             deadline.Truncate(time.Millisecond),
	}
	action := Action{Deadline: &request}
	m.pending = &action
	return cloneAction(action)
}

func (m *Machine) randomDuration(minimumSeconds, maximumSeconds int) (time.Duration, error) {
	span := maximumSeconds - minimumSeconds + 1
	value := m.random.Intn(span)
	if value < 0 || value >= span {
		return 0, fmt.Errorf("random source returned %d outside [0,%d)", value, span)
	}
	return time.Duration(minimumSeconds+value) * time.Second, nil
}

func validState(state delivery.DriverState) bool {
	return state == delivery.DriverStateRed ||
		state == delivery.DriverStateGreen ||
		state == delivery.DriverStateYellow
}

func allowedTransition(from, to delivery.DriverState) bool {
	return (from == delivery.DriverStateRed && to == delivery.DriverStateGreen) ||
		(from == delivery.DriverStateGreen && to == delivery.DriverStateRed)
}

func cloneSnapshot(snapshot delivery.DriverSnapshot) delivery.DriverSnapshot {
	if snapshot.NextTransitionAt != nil {
		nextTransitionAt := *snapshot.NextTransitionAt
		snapshot.NextTransitionAt = &nextTransitionAt
	}
	if snapshot.ActiveAssignmentID != nil {
		activeAssignmentID := *snapshot.ActiveAssignmentID
		snapshot.ActiveAssignmentID = &activeAssignmentID
	}
	return snapshot
}

func cloneAction(action Action) Action {
	if action.Deadline != nil {
		deadline := *action.Deadline
		action.Deadline = &deadline
	}
	if action.Transition != nil {
		transition := *action.Transition
		if transition.NextTransitionAt != nil {
			nextTransitionAt := *transition.NextTransitionAt
			transition.NextTransitionAt = &nextTransitionAt
		}
		action.Transition = &transition
	}
	return action
}
