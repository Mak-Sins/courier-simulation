package simulation

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Mak-Sins/courier-simulation/internal/delivery"
)

func TestDriverDeadlinesPersistBeforeTimersAndRestoreWithoutReroll(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name         string
		state        delivery.DriverState
		changedAt    time.Time
		randomValue  int
		wantDeadline time.Time
	}{
		{
			name:         "red_random_deadline",
			state:        delivery.DriverStateRed,
			randomValue:  45,
			wantDeadline: now.Add(time.Minute),
		},
		{
			name:         "green_idle_deadline",
			state:        delivery.DriverStateGreen,
			changedAt:    now.Add(-30 * time.Second),
			wantDeadline: now.Add(30 * time.Second),
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			clock := &fakeClock{now: now}
			timers := &manualTimerFactory{clock: clock}
			random := &sequenceRandom{values: []int{test.randomValue}}
			runtime := DriverRuntime{Snapshot: delivery.DriverSnapshot{
				DriverID:       "driver-01",
				State:          test.state,
				StateVersion:   3,
				StateChangedAt: test.changedAt,
			}}
			manager, err := NewManager(context.Background(), []DriverRuntime{runtime}, ManagerOptions{
				Clock:         clock,
				TimerFactory:  timers,
				RandomFactory: func() RandomSource { return random },
			})
			if err != nil {
				t.Fatalf("NewManager() error = %v", err)
			}

			event := receiveDueEvent(t, manager.DriverEvents())
			if event.Kind != DriverActionDue || event.Action == nil || event.Action.Deadline == nil {
				manager.Close()
				t.Fatalf("initial driver event = %+v, want selected deadline action", event)
			}
			if got := event.Action.Deadline.Deadline; !got.Equal(test.wantDeadline) {
				manager.Close()
				t.Fatalf("selected deadline = %s, want %s", got, test.wantDeadline)
			}
			if got := timers.count(); got != 0 {
				manager.Close()
				t.Fatalf("local timers before deadline persistence = %d, want 0", got)
			}

			api := &fakeDriverActionAPI{
				scheduleResponse: delivery.CommandResponse{Outcome: "SCHEDULED"},
				beforeSchedule: func() {
					if got := timers.count(); got != 0 {
						t.Errorf("Delivery deadline request observed %d local timers before persistence", got)
					}
				},
			}
			processor, err := NewDriverActionProcessor(manager, api)
			if err != nil {
				manager.Close()
				t.Fatalf("NewDriverActionProcessor() error = %v", err)
			}
			progressBefore := lastProgressTimestamp(t)
			if err := processor.Process(context.Background(), event); err != nil {
				manager.Close()
				t.Fatalf("Process(deadline) error = %v", err)
			}
			if progressAfter := lastProgressTimestamp(t); progressAfter != progressBefore {
				manager.Close()
				t.Fatalf("progress timestamp after deadline scheduling = %v, want unchanged %v",
					progressAfter, progressBefore)
			}
			if len(api.deadlineRequests) != 1 ||
				api.deadlineRequests[0].driverID != runtime.Snapshot.DriverID ||
				api.deadlineRequests[0].request.ExpectedStateVersion != runtime.Snapshot.StateVersion ||
				!api.deadlineRequests[0].request.Deadline.Equal(test.wantDeadline) {
				manager.Close()
				t.Fatalf("persisted deadline requests = %+v", api.deadlineRequests)
			}
			if got := timers.count(); got != 1 {
				manager.Close()
				t.Fatalf("local timers after Delivery persistence = %d, want 1", got)
			}
			manager.Close()

			restartClock := &fakeClock{now: now.Add(10 * time.Second)}
			restartTimers := &manualTimerFactory{clock: restartClock}
			restartRandom := &sequenceRandom{values: []int{0}}
			runtime.Snapshot.NextTransitionAt = &test.wantDeadline
			restarted, err := NewManager(context.Background(), []DriverRuntime{runtime}, ManagerOptions{
				Clock:         restartClock,
				TimerFactory:  restartTimers,
				RandomFactory: func() RandomSource { return restartRandom },
			})
			if err != nil {
				t.Fatalf("restart NewManager() error = %v", err)
			}
			defer restarted.Close()

			if got := restartTimers.count(); got != 1 {
				t.Fatalf("restored local timers = %d, want 1", got)
			}
			if got := restartTimers.timer(0).deadline; !got.Equal(test.wantDeadline) {
				t.Errorf("restored timer deadline = %s, want original %s", got, test.wantDeadline)
			}
			if restartRandom.calls != 0 {
				t.Errorf("random calls after restart = %d, want 0", restartRandom.calls)
			}
			select {
			case event := <-restarted.DriverEvents():
				t.Fatalf("restart rerolled or rescheduled a persisted deadline: %+v", event)
			default:
			}
		})
	}
}

func TestStaleTransitionReconcilesWithoutRetryingAsNewTransition(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	deadline := now
	clock := &fakeClock{now: now}
	timers := &manualTimerFactory{clock: clock}
	manager, err := NewManager(context.Background(), []DriverRuntime{{
		Snapshot: delivery.DriverSnapshot{
			DriverID:         "driver-01",
			State:            delivery.DriverStateRed,
			StateVersion:     4,
			NextTransitionAt: &deadline,
		},
	}}, ManagerOptions{Clock: clock, TimerFactory: timers})
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	defer manager.Close()

	staleEvent := receiveDueEvent(t, manager.DriverEvents())
	if staleEvent.Action == nil || staleEvent.Action.Transition == nil {
		t.Fatalf("initial due event = %+v, want transition action", staleEvent)
	}
	api := &fakeDriverActionAPI{
		transitionError: &delivery.HTTPError{
			Method:     "POST",
			Path:       "/internal/v1/drivers/driver-01/transitions",
			StatusCode: 409,
			Outcome:    "STALE",
		},
		snapshot: delivery.Snapshot{Drivers: []delivery.DriverSnapshot{{
			DriverID:       "driver-01",
			State:          delivery.DriverStateGreen,
			StateVersion:   5,
			StateChangedAt: deadline,
		}}},
	}
	processor, err := NewDriverActionProcessor(manager, api)
	if err != nil {
		t.Fatalf("NewDriverActionProcessor() error = %v", err)
	}
	progressBefore := lastProgressTimestamp(t)
	if err := processor.Process(context.Background(), staleEvent); err != nil {
		t.Fatalf("Process(stale transition) error = %v", err)
	}
	if progressAfter := lastProgressTimestamp(t); progressAfter != progressBefore {
		t.Fatalf("progress timestamp after stale transition = %v, want unchanged %v",
			progressAfter, progressBefore)
	}
	if len(api.transitionRequests) != 1 || api.snapshotCalls != 1 {
		t.Fatalf("transition calls/snapshot calls = %d/%d, want 1/1",
			len(api.transitionRequests), api.snapshotCalls)
	}
	refreshedAction := receiveDueEvent(t, manager.DriverEvents())
	if refreshedAction.Action == nil || refreshedAction.Action.Deadline == nil ||
		!refreshedAction.Action.Deadline.Deadline.Equal(deadline.Add(60*time.Second)) {
		t.Fatalf("refreshed action = %+v, want new GREEN idle deadline", refreshedAction)
	}
}

func TestAcceptedDriverTransitionUpdatesProgress(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	deadline := now
	clock := &fakeClock{now: now}
	timers := &manualTimerFactory{clock: clock}
	manager, err := NewManager(context.Background(), []DriverRuntime{{
		Snapshot: delivery.DriverSnapshot{
			DriverID:         "driver-progress",
			State:            delivery.DriverStateRed,
			StateVersion:     1,
			NextTransitionAt: &deadline,
		},
	}}, ManagerOptions{Clock: clock, TimerFactory: timers})
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	defer manager.Close()

	event := receiveDueEvent(t, manager.DriverEvents())
	if event.Action == nil || event.Action.Transition == nil {
		t.Fatalf("initial driver event = %+v, want transition action", event)
	}
	processor, err := NewDriverActionProcessor(manager, &fakeDriverActionAPI{})
	if err != nil {
		t.Fatalf("NewDriverActionProcessor() error = %v", err)
	}

	progressBefore := lastProgressTimestamp(t)
	time.Sleep(time.Millisecond)
	if err := processor.Process(context.Background(), event); err != nil {
		t.Fatalf("Process(accepted transition) error = %v", err)
	}
	if progressAfter := lastProgressTimestamp(t); progressAfter <= progressBefore {
		t.Fatalf("progress timestamp after accepted transition = %v, want later than %v",
			progressAfter, progressBefore)
	}
}

func TestFailedDriverTransitionDoesNotUpdateProgress(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	deadline := now
	clock := &fakeClock{now: now}
	manager, err := NewManager(context.Background(), []DriverRuntime{{
		Snapshot: delivery.DriverSnapshot{
			DriverID:         "driver-error",
			State:            delivery.DriverStateRed,
			StateVersion:     1,
			NextTransitionAt: &deadline,
		},
	}}, ManagerOptions{Clock: clock, TimerFactory: &manualTimerFactory{clock: clock}})
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	defer manager.Close()

	event := receiveDueEvent(t, manager.DriverEvents())
	if event.Action == nil || event.Action.Transition == nil {
		t.Fatalf("initial driver event = %+v, want transition action", event)
	}
	processor, err := NewDriverActionProcessor(manager, &fakeDriverActionAPI{
		transitionError: errors.New("Delivery unavailable"),
	})
	if err != nil {
		t.Fatalf("NewDriverActionProcessor() error = %v", err)
	}

	progressBefore := lastProgressTimestamp(t)
	if err := processor.Process(context.Background(), event); err == nil {
		t.Fatal("Process(failed transition) error = nil, want an error")
	}
	if progressAfter := lastProgressTimestamp(t); progressAfter != progressBefore {
		t.Fatalf("progress timestamp after failed transition = %v, want unchanged %v",
			progressAfter, progressBefore)
	}
}

type fakeDriverActionAPI struct {
	deadlineRequests   []deadlineCall
	transitionRequests []actionTransitionCall
	scheduleResponse   delivery.CommandResponse
	transitionResponse delivery.CommandResponse
	transitionError    error
	snapshot           delivery.Snapshot
	snapshotCalls      int
	beforeSchedule     func()
}

type deadlineCall struct {
	driverID string
	request  delivery.DeadlineRequest
}

type actionTransitionCall struct {
	driverID string
	request  delivery.TransitionRequest
}

func (f *fakeDriverActionAPI) ApplyTransition(
	_ context.Context,
	driverID string,
	request delivery.TransitionRequest,
) (delivery.CommandResponse, error) {
	f.transitionRequests = append(f.transitionRequests, actionTransitionCall{driverID, request})
	if f.transitionError != nil {
		return delivery.CommandResponse{}, f.transitionError
	}
	response := f.transitionResponse
	if response.Outcome == "" {
		response.Outcome = "APPLIED"
	}
	return response, nil
}

func (f *fakeDriverActionAPI) ScheduleDeadline(
	_ context.Context,
	driverID string,
	request delivery.DeadlineRequest,
) (delivery.CommandResponse, error) {
	if f.beforeSchedule != nil {
		f.beforeSchedule()
	}
	f.deadlineRequests = append(f.deadlineRequests, deadlineCall{driverID, request})
	response := f.scheduleResponse
	if response.Outcome == "" {
		response.Outcome = "APPLIED"
	}
	return response, nil
}

func (f *fakeDriverActionAPI) GetSnapshot(context.Context) (delivery.Snapshot, error) {
	f.snapshotCalls++
	if f.snapshot.Drivers == nil {
		return delivery.Snapshot{}, errors.New("test snapshot was not configured")
	}
	return f.snapshot, nil
}
