package recovery

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/Mak-Sins/courier-simulation/internal/delivery"
)

const maxStaleSnapshotRefreshes = 3

type DeliveryAPI interface {
	GetSnapshot(context.Context) (delivery.Snapshot, error)
	ApplyTransition(context.Context, string, delivery.TransitionRequest) (delivery.CommandResponse, error)
	CompleteAssignment(context.Context, string, delivery.CompletionRequest) (delivery.CommandResponse, error)
}

type State struct {
	Drivers     map[string]Driver
	Assignments map[string]Assignment
}

type Driver struct {
	Snapshot            delivery.DriverSnapshot
	TransitionRemaining time.Duration
}

type Assignment struct {
	Snapshot            delivery.ActiveAssignment
	CompletionRemaining time.Duration
}

func Reconcile(ctx context.Context, api DeliveryAPI, now time.Time) (State, error) {
	if api == nil {
		return State{}, errors.New("Delivery API is required")
	}

	for refresh := 0; refresh <= maxStaleSnapshotRefreshes; refresh++ {
		snapshot, err := api.GetSnapshot(ctx)
		if err != nil {
			return State{}, fmt.Errorf("load Delivery snapshot: %w", err)
		}
		state, err := reconcileSnapshot(ctx, api, snapshot, now)
		if err == nil {
			return state, nil
		}
		if !isStaleTransition(err) || refresh == maxStaleSnapshotRefreshes {
			return State{}, err
		}
	}

	return State{}, errors.New("Delivery snapshot reconciliation did not complete")
}

func reconcileSnapshot(
	ctx context.Context,
	api DeliveryAPI,
	snapshot delivery.Snapshot,
	now time.Time,
) (State, error) {
	state, err := restore(snapshot, now)
	if err != nil {
		return State{}, err
	}

	driverIDs := make([]string, 0, len(state.Drivers))
	for driverID := range state.Drivers {
		driverIDs = append(driverIDs, driverID)
	}
	sort.Strings(driverIDs)
	for _, driverID := range driverIDs {
		driver := state.Drivers[driverID]
		deadline := driver.Snapshot.NextTransitionAt
		if driver.Snapshot.State != delivery.DriverStateRed || deadline == nil || deadline.After(now) {
			continue
		}

		request := delivery.TransitionRequest{
			TransitionID: delivery.StableTransitionID(
				driverID,
				delivery.DriverStateRed,
				driver.Snapshot.StateVersion,
				delivery.DriverStateGreen,
				*deadline,
			),
			ExpectedState:        delivery.DriverStateRed,
			ExpectedStateVersion: driver.Snapshot.StateVersion,
			TargetState:          delivery.DriverStateGreen,
			OccurredAt:           deadline.Truncate(time.Millisecond),
		}
		response, err := api.ApplyTransition(ctx, driverID, request)
		if err != nil {
			return State{}, fmt.Errorf("apply elapsed red-to-green transition for driver %q: %w", driverID, err)
		}
		if response.Outcome != "APPLIED" && response.Outcome != "IDEMPOTENT_REPLAY" {
			return State{}, fmt.Errorf("Delivery returned unexpected transition outcome %q for driver %q", response.Outcome, driverID)
		}

		driver.Snapshot.State = delivery.DriverStateGreen
		driver.Snapshot.StateVersion++
		driver.Snapshot.StateChangedAt = deadline.Truncate(time.Millisecond)
		driver.Snapshot.NextTransitionAt = nil
		state.Drivers[driverID] = driver
	}

	assignmentIDs := make([]string, 0, len(state.Assignments))
	for assignmentID := range state.Assignments {
		assignmentIDs = append(assignmentIDs, assignmentID)
	}
	sort.Strings(assignmentIDs)
	for _, assignmentID := range assignmentIDs {
		assignment := state.Assignments[assignmentID]
		deadline := assignment.Snapshot.CompletionDueAt
		if deadline.After(now) {
			continue
		}

		request := delivery.CompletionRequest{
			CompletionEventID: delivery.StableCompletionEventID(assignmentID),
			CompletedAt:       deadline.Truncate(time.Millisecond),
		}
		response, err := api.CompleteAssignment(ctx, assignmentID, request)
		if err != nil {
			return State{}, fmt.Errorf("complete elapsed assignment %q: %w", assignmentID, err)
		}
		if response.Outcome != "COMPLETED" && response.Outcome != "ALREADY_COMPLETED" {
			return State{}, fmt.Errorf("Delivery returned unexpected completion outcome %q for assignment %q", response.Outcome, assignmentID)
		}

		driver := state.Drivers[assignment.Snapshot.DriverID]
		driver.Snapshot.State = delivery.DriverStateGreen
		driver.Snapshot.StateVersion++
		driver.Snapshot.StateChangedAt = deadline.Truncate(time.Millisecond)
		driver.Snapshot.NextTransitionAt = nil
		driver.Snapshot.ActiveAssignmentID = nil
		state.Drivers[assignment.Snapshot.DriverID] = driver
		delete(state.Assignments, assignmentID)
	}

	return state, nil
}

func restore(snapshot delivery.Snapshot, now time.Time) (State, error) {
	state := State{
		Drivers:     make(map[string]Driver, len(snapshot.Drivers)),
		Assignments: make(map[string]Assignment, len(snapshot.ActiveAssignments)),
	}

	for _, snapshotDriver := range snapshot.Drivers {
		if snapshotDriver.DriverID == "" {
			return State{}, errors.New("Delivery snapshot contains a driver with an empty ID")
		}
		if snapshotDriver.StateVersion < 0 {
			return State{}, fmt.Errorf("Delivery snapshot driver %q has a negative state version", snapshotDriver.DriverID)
		}
		if !validState(snapshotDriver.State) {
			return State{}, fmt.Errorf("Delivery snapshot driver %q has invalid state %q", snapshotDriver.DriverID, snapshotDriver.State)
		}
		if _, exists := state.Drivers[snapshotDriver.DriverID]; exists {
			return State{}, fmt.Errorf("Delivery snapshot contains duplicate driver %q", snapshotDriver.DriverID)
		}
		if snapshotDriver.ActiveAssignmentID != nil && *snapshotDriver.ActiveAssignmentID == "" {
			return State{}, fmt.Errorf("Delivery snapshot driver %q has an empty active assignment ID", snapshotDriver.DriverID)
		}
		if snapshotDriver.State == delivery.DriverStateYellow && snapshotDriver.ActiveAssignmentID == nil {
			return State{}, fmt.Errorf("Delivery snapshot yellow driver %q has no active assignment ID", snapshotDriver.DriverID)
		}
		if snapshotDriver.State != delivery.DriverStateYellow && snapshotDriver.ActiveAssignmentID != nil {
			return State{}, fmt.Errorf("Delivery snapshot non-yellow driver %q has an active assignment ID", snapshotDriver.DriverID)
		}

		driver := Driver{Snapshot: snapshotDriver}
		if snapshotDriver.NextTransitionAt != nil && snapshotDriver.NextTransitionAt.After(now) {
			driver.TransitionRemaining = snapshotDriver.NextTransitionAt.Sub(now)
		}
		state.Drivers[snapshotDriver.DriverID] = driver
	}

	activeAssignmentsByDriver := make(map[string]string, len(snapshot.ActiveAssignments))
	for _, snapshotAssignment := range snapshot.ActiveAssignments {
		if snapshotAssignment.AssignmentID == "" || snapshotAssignment.OrderID == "" || snapshotAssignment.DriverID == "" {
			return State{}, errors.New("Delivery snapshot contains an active assignment with an empty identifier")
		}
		if snapshotAssignment.CompletionDueAt.IsZero() {
			return State{}, fmt.Errorf("Delivery snapshot assignment %q has no completion deadline", snapshotAssignment.AssignmentID)
		}
		if _, exists := state.Assignments[snapshotAssignment.AssignmentID]; exists {
			return State{}, fmt.Errorf("Delivery snapshot contains duplicate assignment %q", snapshotAssignment.AssignmentID)
		}
		driver, exists := state.Drivers[snapshotAssignment.DriverID]
		if !exists {
			return State{}, fmt.Errorf("Delivery snapshot assignment %q references unknown driver %q", snapshotAssignment.AssignmentID, snapshotAssignment.DriverID)
		}
		if driver.Snapshot.State != delivery.DriverStateYellow ||
			driver.Snapshot.ActiveAssignmentID == nil ||
			*driver.Snapshot.ActiveAssignmentID != snapshotAssignment.AssignmentID {
			return State{}, fmt.Errorf("Delivery snapshot assignment %q does not match driver %q state", snapshotAssignment.AssignmentID, snapshotAssignment.DriverID)
		}
		if previousAssignment, exists := activeAssignmentsByDriver[snapshotAssignment.DriverID]; exists {
			return State{}, fmt.Errorf("Delivery snapshot driver %q has multiple active assignments %q and %q", snapshotAssignment.DriverID, previousAssignment, snapshotAssignment.AssignmentID)
		}
		activeAssignmentsByDriver[snapshotAssignment.DriverID] = snapshotAssignment.AssignmentID

		assignment := Assignment{Snapshot: snapshotAssignment}
		if snapshotAssignment.CompletionDueAt.After(now) {
			assignment.CompletionRemaining = snapshotAssignment.CompletionDueAt.Sub(now)
		}
		state.Assignments[snapshotAssignment.AssignmentID] = assignment
	}

	for driverID, driver := range state.Drivers {
		if driver.Snapshot.State == delivery.DriverStateYellow {
			assignmentID := *driver.Snapshot.ActiveAssignmentID
			if _, exists := state.Assignments[assignmentID]; !exists {
				return State{}, fmt.Errorf("Delivery snapshot driver %q references missing active assignment %q", driverID, assignmentID)
			}
		}
	}

	return state, nil
}

func validState(state delivery.DriverState) bool {
	return state == delivery.DriverStateRed ||
		state == delivery.DriverStateGreen ||
		state == delivery.DriverStateYellow
}

func isStaleTransition(err error) bool {
	var responseError *delivery.HTTPError
	return errors.As(err, &responseError) &&
		responseError.StatusCode == 409 &&
		responseError.Outcome == "STALE"
}
