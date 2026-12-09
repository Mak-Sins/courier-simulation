package simulation

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Mak-Sins/courier-simulation/internal/delivery"
)

func TestDuplicateAssignmentDoesNotStartOrResetTimer(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	clock := &fakeClock{now: now}
	timers := &manualTimerFactory{clock: clock}
	driverDeadline := now.Add(time.Minute)
	manager, err := NewManager(context.Background(), []DriverRuntime{{
		Snapshot: delivery.DriverSnapshot{
			DriverID:         "driver-01",
			State:            delivery.DriverStateGreen,
			StateVersion:     4,
			StateChangedAt:   now.Add(-time.Minute),
			NextTransitionAt: &driverDeadline,
		},
	}}, ManagerOptions{Clock: clock, TimerFactory: timers})
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	defer manager.Close()

	request := delivery.AssignmentRequest{
		AssignmentID:    "assignment-01",
		OrderID:         "order-01",
		DriverID:        "driver-01",
		CompletionDueAt: now.Add(40 * time.Second),
	}
	disposition, err := manager.Assign(context.Background(), request)
	if err != nil {
		t.Fatalf("first Assign() error = %v", err)
	}
	if disposition != AssignmentScheduled {
		t.Fatalf("first Assign() disposition = %v, want scheduled", disposition)
	}

	if got := timers.count(); got != 2 {
		t.Fatalf("timer creations after first assignment = %d, want driver and assignment timers", got)
	}
	driverTimer := timers.timer(0)
	assignmentTimer := timers.timer(1)
	if !driverTimer.isStopped() {
		t.Fatal("assignment did not stop the driver's availability timer")
	}
	if got, want := assignmentTimer.deadline, request.CompletionDueAt; !got.Equal(want) {
		t.Fatalf("assignment timer deadline = %s, want %s", got, want)
	}

	disposition, err = manager.Assign(context.Background(), request)
	if err != nil {
		t.Fatalf("duplicate Assign() error = %v", err)
	}
	if disposition != AssignmentAlreadyScheduled {
		t.Fatalf("duplicate Assign() disposition = %v, want already scheduled", disposition)
	}
	if got := timers.count(); got != 2 {
		t.Fatalf("timer creations after duplicate assignment = %d, want 2", got)
	}
	if assignmentTimer.isStopped() {
		t.Fatal("duplicate assignment stopped the existing completion timer")
	}

	conflicting := request
	conflicting.CompletionDueAt = request.CompletionDueAt.Add(time.Second)
	if _, err := manager.Assign(context.Background(), conflicting); !errors.Is(err, ErrAssignmentConflict) {
		t.Fatalf("conflicting duplicate error = %v, want ErrAssignmentConflict", err)
	}
	other := request
	other.AssignmentID = "assignment-02"
	if _, err := manager.Assign(context.Background(), other); !errors.Is(err, ErrDriverHasActiveAssignment) {
		t.Fatalf("second active assignment error = %v, want ErrDriverHasActiveAssignment", err)
	}
	if err := manager.ArmDriverTimer(context.Background(), request.DriverID, now.Add(2*time.Minute)); !errors.Is(err, ErrDriverHasActiveAssignment) {
		t.Fatalf("arming availability timer during assignment error = %v, want ErrDriverHasActiveAssignment", err)
	}
	if got := timers.count(); got != 2 {
		t.Fatalf("timer creations after rejected commands = %d, want 2", got)
	}

	assignmentTimer.fire()
	event := receiveDueEvent(t, manager.AssignmentEvents())
	if event.Kind != AssignmentCompletionDue ||
		event.DriverID != request.DriverID ||
		event.Assignment.AssignmentID != request.AssignmentID ||
		!event.Deadline.Equal(request.CompletionDueAt) {
		t.Fatalf("assignment timer event = %+v, want one completion event for the original deadline", event)
	}

	disposition, err = manager.Assign(context.Background(), request)
	if err != nil || disposition != AssignmentAlreadyScheduled {
		t.Fatalf("duplicate after timer expiry = %v, %v; want already scheduled", disposition, err)
	}
	if got := timers.count(); got != 2 {
		t.Fatalf("timer creations after expired duplicate = %d, want 2", got)
	}
	select {
	case event := <-manager.AssignmentEvents():
		t.Fatalf("duplicate assignment emitted another timer event: %+v", event)
	default:
	}
}

func TestConcurrentAssignmentsAreSerializedPerDriver(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	clock := &fakeClock{now: now}
	timers := &manualTimerFactory{clock: clock}
	manager, err := NewManager(context.Background(), []DriverRuntime{
		{Snapshot: delivery.DriverSnapshot{
			DriverID:       "driver-01",
			State:          delivery.DriverStateGreen,
			StateVersion:   1,
			StateChangedAt: now,
		}},
		{Snapshot: delivery.DriverSnapshot{
			DriverID:       "driver-02",
			State:          delivery.DriverStateRed,
			StateVersion:   3,
			StateChangedAt: now,
		}},
	}, ManagerOptions{Clock: clock, TimerFactory: timers})
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	defer manager.Close()

	requests := []delivery.AssignmentRequest{
		{
			AssignmentID:    "assignment-01",
			OrderID:         "order-01",
			DriverID:        "driver-01",
			CompletionDueAt: now.Add(time.Minute),
		},
		{
			AssignmentID:    "assignment-02",
			OrderID:         "order-02",
			DriverID:        "driver-02",
			CompletionDueAt: now.Add(2 * time.Minute),
		},
	}
	results := make(chan AssignmentDisposition, len(requests)*2)
	errors := make(chan error, len(requests)*2)
	var callers sync.WaitGroup
	for _, request := range requests {
		request := request
		for range 2 {
			callers.Add(1)
			go func() {
				defer callers.Done()
				disposition, err := manager.Assign(context.Background(), request)
				if err != nil {
					errors <- err
					return
				}
				results <- disposition
			}()
		}
	}
	callers.Wait()
	close(results)
	close(errors)

	for err := range errors {
		t.Errorf("concurrent Assign() error = %v", err)
	}
	scheduled, duplicates := 0, 0
	for disposition := range results {
		switch disposition {
		case AssignmentScheduled:
			scheduled++
		case AssignmentAlreadyScheduled:
			duplicates++
		default:
			t.Errorf("unexpected assignment disposition %d", disposition)
		}
	}
	if scheduled != len(requests) || duplicates != len(requests) {
		t.Errorf("scheduled/duplicate responses = %d/%d, want %d/%d",
			scheduled, duplicates, len(requests), len(requests))
	}
	if got := timers.count(); got != len(requests) {
		t.Errorf("timer creations = %d, want one per driver", got)
	}
}

func TestManagerArmsPersistedDriverDeadlineOnCommand(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	clock := &fakeClock{now: now}
	timers := &manualTimerFactory{clock: clock}
	manager, err := NewManager(context.Background(), []DriverRuntime{{
		Snapshot: delivery.DriverSnapshot{
			DriverID:       "driver-01",
			State:          delivery.DriverStateRed,
			StateVersion:   2,
			StateChangedAt: now.Add(-time.Minute),
		},
	}}, ManagerOptions{Clock: clock, TimerFactory: timers})
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	defer manager.Close()

	if got := timers.count(); got != 0 {
		t.Fatalf("timers before persisted deadline command = %d, want 0", got)
	}
	deadline := now.Add(15 * time.Second)
	if err := manager.ArmDriverTimer(context.Background(), "driver-01", deadline); err != nil {
		t.Fatalf("ArmDriverTimer() error = %v", err)
	}
	if got := timers.count(); got != 1 {
		t.Fatalf("timers after persisted deadline command = %d, want 1", got)
	}

	timers.timer(0).fire()
	event := receiveDueEvent(t, manager.DriverEvents())
	if event.Kind != DriverTransitionDue || event.DriverID != "driver-01" || !event.Deadline.Equal(deadline) {
		t.Fatalf("driver timer event = %+v, want transition due at %s", event, deadline)
	}
}

func TestManagerRestoresActiveAssignmentDeadline(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	clock := &fakeClock{now: now}
	timers := &manualTimerFactory{clock: clock}
	assignment := delivery.ActiveAssignment{
		AssignmentID:    "assignment-restored",
		OrderID:         "order-restored",
		DriverID:        "driver-yellow",
		CompletionDueAt: now.Add(25 * time.Second),
	}
	assignmentID := assignment.AssignmentID
	manager, err := NewManager(context.Background(), []DriverRuntime{{
		Snapshot: delivery.DriverSnapshot{
			DriverID:           assignment.DriverID,
			State:              delivery.DriverStateYellow,
			StateVersion:       9,
			ActiveAssignmentID: &assignmentID,
		},
		Assignment: &assignment,
	}}, ManagerOptions{Clock: clock, TimerFactory: timers})
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	defer manager.Close()

	if got := timers.count(); got != 1 {
		t.Fatalf("restored timer count = %d, want one assignment timer", got)
	}
	if got, want := timers.timer(0).deadline, assignment.CompletionDueAt; !got.Equal(want) {
		t.Fatalf("restored assignment deadline = %s, want %s", got, want)
	}

	timers.timer(0).fire()
	event := receiveDueEvent(t, manager.AssignmentEvents())
	if event.Kind != AssignmentCompletionDue || event.Assignment.AssignmentID != assignment.AssignmentID {
		t.Fatalf("restored assignment event = %+v, want completion due", event)
	}
}

func receiveDueEvent(t *testing.T, events <-chan DueEvent) DueEvent {
	t.Helper()
	select {
	case event, ok := <-events:
		if !ok {
			t.Fatal("manager closed before emitting due event")
		}
		return event
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for due event")
		return DueEvent{}
	}
}

type manualTimerFactory struct {
	mu     sync.Mutex
	clock  Clock
	timers []*manualTimer
}

func (f *manualTimerFactory) NewTimer(delay time.Duration) Timer {
	timer := &manualTimer{
		deadline: f.clock.Now().Add(delay),
		channel:  make(chan time.Time, 1),
	}
	f.mu.Lock()
	f.timers = append(f.timers, timer)
	f.mu.Unlock()
	return timer
}

func (f *manualTimerFactory) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.timers)
}

func (f *manualTimerFactory) timer(index int) *manualTimer {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.timers[index]
}

type manualTimer struct {
	mu       sync.Mutex
	deadline time.Time
	channel  chan time.Time
	stopped  bool
}

func (t *manualTimer) C() <-chan time.Time {
	return t.channel
}

func (t *manualTimer) Stop() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	wasActive := !t.stopped
	t.stopped = true
	return wasActive
}

func (t *manualTimer) isStopped() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.stopped
}

func (t *manualTimer) fire() {
	t.mu.Lock()
	stopped := t.stopped
	t.mu.Unlock()
	if !stopped {
		t.channel <- t.deadline
	}
}
