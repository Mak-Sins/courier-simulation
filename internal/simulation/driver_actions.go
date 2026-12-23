package simulation

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Mak-Sins/courier-simulation/internal/delivery"
	"github.com/Mak-Sins/courier-simulation/internal/metrics"
)

type DriverActionAPI interface {
	ApplyTransition(context.Context, string, delivery.TransitionRequest) (delivery.CommandResponse, error)
	ScheduleDeadline(context.Context, string, delivery.DeadlineRequest) (delivery.CommandResponse, error)
	GetSnapshot(context.Context) (delivery.Snapshot, error)
}

type DriverActionProcessor struct {
	manager *Manager
	api     DriverActionAPI
}

func NewDriverActionProcessor(manager *Manager, api DriverActionAPI) (*DriverActionProcessor, error) {
	if manager == nil {
		return nil, errors.New("simulation manager is required")
	}
	if api == nil {
		return nil, errors.New("Delivery API is required")
	}
	return &DriverActionProcessor{manager: manager, api: api}, nil
}

func (p *DriverActionProcessor) Process(ctx context.Context, event DueEvent) error {
	if ctx == nil {
		return errors.New("driver action context is required")
	}
	if event.Kind == DriverActionFailed {
		if event.Err == nil {
			return fmt.Errorf("driver %q emitted an action failure without an error", event.DriverID)
		}
		return fmt.Errorf("simulation action failed for driver %q: %w", event.DriverID, event.Err)
	}
	if event.Kind != DriverActionDue {
		return fmt.Errorf("cannot process due event of kind %q as a driver action", event.Kind)
	}
	if event.DriverID == "" || event.Action == nil {
		return errors.New("driver action event is missing its driver ID or action")
	}
	action := *event.Action
	if (action.Deadline == nil) == (action.Transition == nil) {
		return errors.New("driver action must contain exactly one deadline or transition")
	}

	var response delivery.CommandResponse
	var err error
	start := time.Now()
	if action.Deadline != nil {
		response, err = p.api.ScheduleDeadline(ctx, event.DriverID, *action.Deadline)
	} else {
		response, err = p.api.ApplyTransition(ctx, event.DriverID, *action.Transition)
	}
	outcome := "success"
	if err != nil {
		if isStaleAction(err) {
			metrics.ObserveCallback("transition", "stale", time.Since(start).Seconds())
			return p.reconcileDriver(ctx, event.DriverID)
		}
		metrics.ObserveCallback("transition", "error", time.Since(start).Seconds())
		return fmt.Errorf("apply simulation action for driver %q: %w", event.DriverID, err)
	}
	acceptedDeadline := action.Deadline != nil &&
		(response.Outcome == "SCHEDULED" || response.Outcome == "IDEMPOTENT_REPLAY")
	acceptedTransition := action.Transition != nil &&
		(response.Outcome == "APPLIED" || response.Outcome == "IDEMPOTENT_REPLAY")
	if !acceptedDeadline && !acceptedTransition {
		metrics.ObserveCallback("transition", "unexpected", time.Since(start).Seconds())
		return fmt.Errorf("Delivery returned unexpected action outcome %q for driver %q",
			response.Outcome, event.DriverID)
	}
	if err := p.manager.ConfirmDriverAction(ctx, event.DriverID); err != nil {
		return fmt.Errorf("confirm Delivery action for driver %q: %w", event.DriverID, err)
	}
	if action.Transition != nil {
		metrics.ObserveProgress()
		metrics.ObserveTransition(string(action.Transition.TargetState))
		metrics.ObserveCallback("transition", outcome, time.Since(start).Seconds())
	} else {
		metrics.ObserveCallback("deadline", outcome, time.Since(start).Seconds())
	}
	return nil
}

func (p *DriverActionProcessor) Run(ctx context.Context) error {
	if ctx == nil {
		return errors.New("driver action context is required")
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case event, open := <-p.manager.DriverEvents():
			if !open {
				if ctx.Err() != nil {
					return nil
				}
				return errors.New("driver action event stream closed unexpectedly")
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

func (p *DriverActionProcessor) reconcileDriver(ctx context.Context, driverID string) error {
	snapshot, err := p.api.GetSnapshot(ctx)
	if err != nil {
		return fmt.Errorf("load Delivery snapshot after stale action for driver %q: %w", driverID, err)
	}
	runtime, err := runtimeForDriver(snapshot, driverID)
	if err != nil {
		return fmt.Errorf("find driver %q after stale action: %w", driverID, err)
	}
	if err := p.manager.ReconcileDriver(ctx, runtime); err != nil {
		return fmt.Errorf("reconcile driver %q after stale action: %w", driverID, err)
	}
	return nil
}

func isStaleAction(err error) bool {
	var responseError *delivery.HTTPError
	return errors.As(err, &responseError) &&
		responseError.StatusCode == 409 &&
		responseError.Outcome == "STALE"
}
