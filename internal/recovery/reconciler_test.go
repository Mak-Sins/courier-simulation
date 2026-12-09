package recovery

import (
	"context"
	"testing"
	"time"

	"github.com/Mak-Sins/courier-simulation/internal/delivery"
)

func TestReconcileRestoresFutureTimersWithRemainingTime(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	redDeadline := now.Add(15 * time.Second)
	greenDeadline := now.Add(-5 * time.Second)
	assignmentDeadline := now.Add(40 * time.Second)
	assignmentID := "assignment-future"
	api := &fakeDeliveryAPI{
		snapshot: delivery.Snapshot{
			Drivers: []delivery.DriverSnapshot{
				testDriver("driver-red", delivery.DriverStateRed, 2, &redDeadline, nil),
				testDriver("driver-green", delivery.DriverStateGreen, 4, &greenDeadline, nil),
				testDriver("driver-yellow", delivery.DriverStateYellow, 6, &assignmentDeadline, &assignmentID),
			},
			ActiveAssignments: []delivery.ActiveAssignment{
				{
					AssignmentID:    assignmentID,
					OrderID:         "order-future",
					DriverID:        "driver-yellow",
					CompletionDueAt: assignmentDeadline,
				},
			},
		},
	}

	state, err := Reconcile(context.Background(), api, now)
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if got := state.Drivers["driver-red"].TransitionRemaining; got != 15*time.Second {
		t.Errorf("red transition remaining = %s, want 15s", got)
	}
	if got := state.Drivers["driver-green"].TransitionRemaining; got != 0 {
		t.Errorf("elapsed green timer remaining = %s, want 0", got)
	}
	if got := state.Assignments[assignmentID].CompletionRemaining; got != 40*time.Second {
		t.Errorf("assignment completion remaining = %s, want 40s", got)
	}
	if len(api.transitionRequests) != 0 || len(api.completionRequests) != 0 {
		t.Errorf("future work was submitted: transitions=%d completions=%d",
			len(api.transitionRequests), len(api.completionRequests))
	}
}

func TestReconcileSubmitsElapsedTransitionAndAssignmentOnce(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	transitionDeadline := now.Add(-10*time.Second + 123*time.Microsecond)
	completionDeadline := now.Add(-5*time.Second + 456*time.Microsecond)
	assignmentID := "assignment-elapsed"
	api := &fakeDeliveryAPI{
		snapshot: delivery.Snapshot{
			Drivers: []delivery.DriverSnapshot{
				testDriver("driver-red", delivery.DriverStateRed, 3, &transitionDeadline, nil),
				testDriver("driver-yellow", delivery.DriverStateYellow, 7, &completionDeadline, &assignmentID),
			},
			ActiveAssignments: []delivery.ActiveAssignment{
				{
					AssignmentID:    assignmentID,
					OrderID:         "order-elapsed",
					DriverID:        "driver-yellow",
					CompletionDueAt: completionDeadline,
				},
			},
		},
		transitionResponse: delivery.CommandResponse{Outcome: "APPLIED"},
		completionResponse: delivery.CommandResponse{Outcome: "COMPLETED"},
	}

	state, err := Reconcile(context.Background(), api, now)
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if len(api.transitionRequests) != 1 {
		t.Fatalf("transition calls = %d, want 1", len(api.transitionRequests))
	}
	transition := api.transitionRequests[0]
	if transition.driverID != "driver-red" ||
		transition.request.TransitionID != delivery.StableTransitionID(
			"driver-red", delivery.DriverStateRed, 3, delivery.DriverStateGreen, transitionDeadline) ||
		transition.request.ExpectedStateVersion != 3 ||
		transition.request.OccurredAt != transitionDeadline.Truncate(time.Millisecond) ||
		transition.request.TargetState != delivery.DriverStateGreen {
		t.Errorf("elapsed transition request = %+v, want stable RED-to-GREEN transition", transition)
	}
	if len(api.completionRequests) != 1 {
		t.Fatalf("completion calls = %d, want 1", len(api.completionRequests))
	}
	completion := api.completionRequests[0]
	if completion.assignmentID != assignmentID ||
		completion.request.CompletionEventID != delivery.StableCompletionEventID(assignmentID) ||
		completion.request.CompletedAt != completionDeadline.Truncate(time.Millisecond) {
		t.Errorf("elapsed completion request = %+v, want stable completion callback", completion)
	}

	restoredRed := state.Drivers["driver-red"].Snapshot
	if restoredRed.State != delivery.DriverStateGreen || restoredRed.StateVersion != 4 ||
		restoredRed.NextTransitionAt != nil {
		t.Errorf("restored red driver after transition = %+v, want GREEN/version 4/no deadline", restoredRed)
	}
	restoredYellow := state.Drivers["driver-yellow"].Snapshot
	if restoredYellow.State != delivery.DriverStateGreen || restoredYellow.StateVersion != 8 ||
		restoredYellow.ActiveAssignmentID != nil || len(state.Assignments) != 0 {
		t.Errorf("restored yellow driver after completion = %+v, assignments=%d", restoredYellow, len(state.Assignments))
	}
}

func TestReconcileRefreshesSnapshotAfterStaleTransition(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	deadline := now.Add(-time.Second)
	api := &fakeDeliveryAPI{
		snapshots: []delivery.Snapshot{
			{Drivers: []delivery.DriverSnapshot{
				testDriver("driver-01", delivery.DriverStateRed, 4, &deadline, nil),
			}},
			{Drivers: []delivery.DriverSnapshot{
				testDriver("driver-01", delivery.DriverStateGreen, 5, nil, nil),
			}},
		},
		transitionErrors: []error{
			&delivery.HTTPError{
				Method:     "POST",
				Path:       "/internal/v1/drivers/driver-01/transitions",
				StatusCode: 409,
				Outcome:    "STALE",
			},
		},
	}

	state, err := Reconcile(context.Background(), api, now)
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if api.snapshotCalls != 2 || len(api.transitionRequests) != 1 {
		t.Errorf("snapshot calls = %d, transition calls = %d; want 2 and 1",
			api.snapshotCalls, len(api.transitionRequests))
	}
	if driver := state.Drivers["driver-01"].Snapshot; driver.State != delivery.DriverStateGreen || driver.StateVersion != 5 {
		t.Errorf("reconciled driver = %+v, want fresh GREEN/version 5 state", driver)
	}
}

func TestReconcileRejectsInconsistentSnapshot(t *testing.T) {
	api := &fakeDeliveryAPI{
		snapshot: delivery.Snapshot{
			Drivers: []delivery.DriverSnapshot{
				testDriver("driver-01", delivery.DriverStateYellow, 1, nil, nil),
			},
		},
	}

	_, err := Reconcile(context.Background(), api, time.Now())
	if err == nil {
		t.Fatal("Reconcile() error = nil, want inconsistent snapshot error")
	}
	if len(api.transitionRequests) != 0 || len(api.completionRequests) != 0 {
		t.Errorf("invalid snapshot caused Delivery calls: transitions=%d completions=%d",
			len(api.transitionRequests), len(api.completionRequests))
	}
}

type fakeDeliveryAPI struct {
	snapshot           delivery.Snapshot
	snapshots          []delivery.Snapshot
	snapshotCalls      int
	transitionRequests []transitionCall
	completionRequests []completionCall
	transitionResponse delivery.CommandResponse
	completionResponse delivery.CommandResponse
	transitionErrors   []error
}

func (f *fakeDeliveryAPI) GetSnapshot(context.Context) (delivery.Snapshot, error) {
	if f.snapshotCalls < len(f.snapshots) {
		snapshot := f.snapshots[f.snapshotCalls]
		f.snapshotCalls++
		return snapshot, nil
	}
	f.snapshotCalls++
	return f.snapshot, nil
}

func (f *fakeDeliveryAPI) ApplyTransition(
	_ context.Context,
	driverID string,
	request delivery.TransitionRequest,
) (delivery.CommandResponse, error) {
	f.transitionRequests = append(f.transitionRequests, transitionCall{driverID, request})
	callIndex := len(f.transitionRequests) - 1
	if callIndex < len(f.transitionErrors) && f.transitionErrors[callIndex] != nil {
		return delivery.CommandResponse{}, f.transitionErrors[callIndex]
	}
	response := f.transitionResponse
	if response.Outcome == "" {
		response.Outcome = "APPLIED"
	}
	return response, nil
}

func (f *fakeDeliveryAPI) CompleteAssignment(
	_ context.Context,
	assignmentID string,
	request delivery.CompletionRequest,
) (delivery.CommandResponse, error) {
	f.completionRequests = append(f.completionRequests, completionCall{assignmentID, request})
	response := f.completionResponse
	if response.Outcome == "" {
		response.Outcome = "COMPLETED"
	}
	return response, nil
}

type transitionCall struct {
	driverID string
	request  delivery.TransitionRequest
}

type completionCall struct {
	assignmentID string
	request      delivery.CompletionRequest
}

func testDriver(
	driverID string,
	state delivery.DriverState,
	version int64,
	nextTransitionAt *time.Time,
	activeAssignmentID *string,
) delivery.DriverSnapshot {
	return delivery.DriverSnapshot{
		DriverID:           driverID,
		State:              state,
		StateVersion:       version,
		StateChangedAt:     time.Date(2026, 12, 9, 11, 0, 0, 0, time.UTC),
		NextTransitionAt:   nextTransitionAt,
		ActiveAssignmentID: activeAssignmentID,
	}
}

var _ DeliveryAPI = (*fakeDeliveryAPI)(nil)
