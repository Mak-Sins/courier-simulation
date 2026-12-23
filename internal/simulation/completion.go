package simulation

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Mak-Sins/courier-simulation/internal/delivery"
	"github.com/Mak-Sins/courier-simulation/internal/metrics"
)

type CompletionAPI interface {
	CompleteAssignment(context.Context, string, delivery.CompletionRequest) (delivery.CommandResponse, error)
	GetSnapshot(context.Context) (delivery.Snapshot, error)
}

type CompletionProcessor struct {
	manager *Manager
	api     CompletionAPI
}

func NewCompletionProcessor(manager *Manager, api CompletionAPI) (*CompletionProcessor, error) {
	if manager == nil {
		return nil, errors.New("simulation manager is required")
	}
	if api == nil {
		return nil, errors.New("Delivery API is required")
	}
	return &CompletionProcessor{manager: manager, api: api}, nil
}

func (p *CompletionProcessor) Process(ctx context.Context, event DueEvent) error {
	if ctx == nil {
		return errors.New("completion context is required")
	}
	if event.Kind != AssignmentCompletionDue {
		return fmt.Errorf("cannot process due event of kind %q as an assignment completion", event.Kind)
	}
	assignment := event.Assignment
	if assignment.AssignmentID == "" || assignment.OrderID == "" || assignment.DriverID == "" {
		return errors.New("completion event is missing assignment identifiers")
	}
	if event.DriverID != assignment.DriverID {
		return errors.New("completion event driver does not match assignment driver")
	}
	if assignment.CompletionDueAt.IsZero() || !event.Deadline.Equal(assignment.CompletionDueAt) {
		return errors.New("completion event deadline does not match assignment deadline")
	}

	request := delivery.CompletionRequest{
		CompletionEventID: delivery.StableCompletionEventID(assignment.AssignmentID),
		CompletedAt:       event.Deadline.Truncate(time.Millisecond),
	}
	start := time.Now()
	response, err := p.api.CompleteAssignment(ctx, assignment.AssignmentID, request)
	if err != nil {
		metrics.ObserveCallback("completion", "error", time.Since(start).Seconds())
		return fmt.Errorf("complete assignment %q in Delivery: %w", assignment.AssignmentID, err)
	}
	if response.Outcome != "COMPLETED" && response.Outcome != "ALREADY_COMPLETED" {
		metrics.ObserveCallback("completion", "unexpected", time.Since(start).Seconds())
		return fmt.Errorf("Delivery returned unexpected completion outcome %q for assignment %q",
			response.Outcome, assignment.AssignmentID)
	}
	metrics.ObserveProgress()
	metrics.ObserveCallback("completion", "success", time.Since(start).Seconds())

	snapshot, err := p.api.GetSnapshot(ctx)
	if err != nil {
		return fmt.Errorf("refresh driver %q after completing assignment %q: %w",
			assignment.DriverID, assignment.AssignmentID, err)
	}
	runtime, err := runtimeForDriver(snapshot, assignment.DriverID)
	if err != nil {
		return fmt.Errorf("refresh driver %q after completing assignment %q: %w",
			assignment.DriverID, assignment.AssignmentID, err)
	}
	if err := p.manager.ReconcileDriver(ctx, runtime); err != nil {
		return fmt.Errorf("reconcile driver %q after completing assignment %q: %w",
			assignment.DriverID, assignment.AssignmentID, err)
	}
	return nil
}

func (p *CompletionProcessor) Run(ctx context.Context) error {
	if ctx == nil {
		return errors.New("completion context is required")
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case event, open := <-p.manager.AssignmentEvents():
			if !open {
				if ctx.Err() != nil {
					return nil
				}
				return errors.New("assignment event stream closed unexpectedly")
			}
			if err := p.Process(ctx, event); err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return err
			}
		}
	}
}

func runtimeForDriver(snapshot delivery.Snapshot, driverID string) (DriverRuntime, error) {
	var driver *delivery.DriverSnapshot
	for index := range snapshot.Drivers {
		if snapshot.Drivers[index].DriverID != driverID {
			continue
		}
		if driver != nil {
			return DriverRuntime{}, fmt.Errorf("Delivery snapshot contains duplicate driver %q", driverID)
		}
		driver = &snapshot.Drivers[index]
	}
	if driver == nil {
		return DriverRuntime{}, fmt.Errorf("Delivery snapshot does not contain driver %q", driverID)
	}

	var activeAssignment *delivery.ActiveAssignment
	for index := range snapshot.ActiveAssignments {
		if snapshot.ActiveAssignments[index].DriverID != driverID {
			continue
		}
		if activeAssignment != nil {
			return DriverRuntime{}, fmt.Errorf("Delivery snapshot contains multiple active assignments for driver %q", driverID)
		}
		activeAssignment = &snapshot.ActiveAssignments[index]
	}

	runtime := DriverRuntime{Snapshot: *driver}
	if activeAssignment != nil {
		assignment := *activeAssignment
		runtime.Assignment = &assignment
	}
	return runtime, nil
}
