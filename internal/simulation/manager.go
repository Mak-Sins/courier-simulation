package simulation

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Mak-Sins/courier-simulation/internal/delivery"
	"github.com/Mak-Sins/courier-simulation/internal/metrics"
)

var (
	ErrManagerStopped            = errors.New("simulation manager is stopped")
	ErrDriverNotFound            = errors.New("simulation driver not found")
	ErrDriverHasActiveAssignment = errors.New("simulation driver already has an active assignment")
	ErrAssignmentConflict        = errors.New("assignment ID is already active with different content")
)

type Timer interface {
	C() <-chan time.Time
	Stop() bool
}

type TimerFactory interface {
	NewTimer(time.Duration) Timer
}

type ManagerOptions struct {
	Clock         Clock
	TimerFactory  TimerFactory
	RandomFactory func() RandomSource
}

type DriverRuntime struct {
	Snapshot   delivery.DriverSnapshot
	Assignment *delivery.ActiveAssignment
}

type AssignmentDisposition int

const (
	AssignmentScheduled AssignmentDisposition = iota + 1
	AssignmentAlreadyScheduled
)

type DueKind string

const (
	DriverActionDue         DueKind = "driver_action"
	DriverActionFailed      DueKind = "driver_action_failed"
	AssignmentCompletionDue DueKind = "assignment_completion"
)

type DueEvent struct {
	DriverID   string
	Kind       DueKind
	Deadline   time.Time
	Assignment delivery.AssignmentRequest
	Action     *Action
	Err        error
}

type Manager struct {
	ctx              context.Context
	cancel           context.CancelFunc
	clock            Clock
	timers           TimerFactory
	workers          map[string]*driverWorker
	driverEvents     chan DueEvent
	assignmentEvents chan DueEvent
	done             chan struct{}
	wg               sync.WaitGroup
	closeOnce        sync.Once
}

type driverWorker struct {
	manager         *Manager
	driverID        string
	snapshot        delivery.DriverSnapshot
	machine         *Machine
	assignment      *delivery.AssignmentRequest
	driverTimer     Timer
	assignmentTimer Timer
	commands        chan any
	ready           chan error
}

type assignCommand struct {
	request delivery.AssignmentRequest
	result  chan assignResult
}

type assignResult struct {
	disposition AssignmentDisposition
	err         error
}

type confirmActionCommand struct {
	result chan error
}

type reconcileCommand struct {
	runtime DriverRuntime
	result  chan error
}

func NewManager(ctx context.Context, runtimes []DriverRuntime, options ManagerOptions) (*Manager, error) {
	if ctx == nil {
		return nil, errors.New("manager context is required")
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("manager context is already canceled: %w", err)
	}

	clock := options.Clock
	if clock == nil {
		clock = realClock{}
	}
	timers := options.TimerFactory
	if timers == nil {
		timers = realTimerFactory{}
	}
	randomFactory := options.RandomFactory

	managerContext, cancel := context.WithCancel(ctx)
	manager := &Manager{
		ctx:              managerContext,
		cancel:           cancel,
		clock:            clock,
		timers:           timers,
		workers:          make(map[string]*driverWorker, len(runtimes)),
		driverEvents:     make(chan DueEvent, max(1, len(runtimes))),
		assignmentEvents: make(chan DueEvent, max(1, len(runtimes))),
		done:             make(chan struct{}),
	}
	metrics.SetActiveDrivers(len(runtimes))
	metrics.SetActiveAssignmentTimers(0)
	metrics.SetActiveDriverTimers(0)
	for _, runtime := range runtimes {
		if err := validateRuntime(runtime); err != nil {
			cancel()
			return nil, err
		}
		driverID := runtime.Snapshot.DriverID
		if _, exists := manager.workers[driverID]; exists {
			cancel()
			return nil, fmt.Errorf("duplicate simulation driver %q", driverID)
		}
		var random RandomSource
		if randomFactory != nil {
			random = randomFactory()
			if random == nil {
				cancel()
				return nil, errors.New("random factory returned a nil source")
			}
		}
		machine, err := NewMachine(runtime.Snapshot, clock, random)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("create machine for driver %q: %w", driverID, err)
		}
		worker := &driverWorker{
			manager:  manager,
			driverID: driverID,
			snapshot: cloneSnapshot(runtime.Snapshot),
			machine:  machine,
			commands: make(chan any),
			ready:    make(chan error, 1),
		}
		if runtime.Assignment != nil {
			worker.assignment = assignmentRequest(*runtime.Assignment)
		}
		manager.workers[driverID] = worker
	}

	for _, worker := range manager.workers {
		manager.wg.Add(1)
		go worker.run()
	}
	for _, worker := range manager.workers {
		select {
		case err := <-worker.ready:
			if err != nil {
				manager.cancel()
				manager.wg.Wait()
				return nil, fmt.Errorf("start driver %q: %w", worker.driverID, err)
			}
		case <-manager.ctx.Done():
			manager.cancel()
			manager.wg.Wait()
			return nil, fmt.Errorf("start simulation workers: %w", manager.ctx.Err())
		}
	}

	go func() {
		manager.wg.Wait()
		close(manager.driverEvents)
		close(manager.assignmentEvents)
		close(manager.done)
	}()
	return manager, nil
}

func (m *Manager) DriverEvents() <-chan DueEvent {
	return m.driverEvents
}

func (m *Manager) AssignmentEvents() <-chan DueEvent {
	return m.assignmentEvents
}

// Assign serializes an assignment accepted by Delivery; duplicate content reuses its timer.
func (m *Manager) Assign(ctx context.Context, request delivery.AssignmentRequest) (AssignmentDisposition, error) {
	if err := validateAssignmentRequest(request); err != nil {
		return 0, err
	}
	worker, err := m.worker(request.DriverID)
	if err != nil {
		return 0, err
	}
	result := make(chan assignResult, 1)
	if err := m.enqueue(ctx, worker, assignCommand{request: request, result: result}); err != nil {
		return 0, err
	}
	select {
	case response := <-result:
		return response.disposition, response.err
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-m.ctx.Done():
		return 0, ErrManagerStopped
	}
}

// ConfirmDriverAction confirms a successful Delivery action and arms the next persisted deadline.
func (m *Manager) ConfirmDriverAction(ctx context.Context, driverID string) error {
	worker, err := m.worker(driverID)
	if err != nil {
		return err
	}
	result := make(chan error, 1)
	if err := m.enqueue(ctx, worker, confirmActionCommand{result: result}); err != nil {
		return err
	}
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-m.ctx.Done():
		return ErrManagerStopped
	}
}

// ReconcileDriver replaces local state with an authoritative Delivery runtime snapshot.
func (m *Manager) ReconcileDriver(ctx context.Context, runtime DriverRuntime) error {
	runtime = cloneRuntime(runtime)
	if err := validateRuntime(runtime); err != nil {
		return err
	}
	worker, err := m.worker(runtime.Snapshot.DriverID)
	if err != nil {
		return err
	}
	result := make(chan error, 1)
	command := reconcileCommand{runtime: runtime, result: result}
	if err := m.enqueue(ctx, worker, command); err != nil {
		return err
	}
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-m.ctx.Done():
		return ErrManagerStopped
	}
}

func (m *Manager) Close() {
	m.closeOnce.Do(m.cancel)
	<-m.done
	metrics.SetActiveDrivers(0)
	metrics.SetActiveAssignmentTimers(0)
	metrics.SetActiveDriverTimers(0)
}

func (m *Manager) worker(driverID string) (*driverWorker, error) {
	if err := m.ctx.Err(); err != nil {
		return nil, ErrManagerStopped
	}
	worker, exists := m.workers[driverID]
	if !exists {
		return nil, fmt.Errorf("%w: %q", ErrDriverNotFound, driverID)
	}
	return worker, nil
}

func (m *Manager) enqueue(ctx context.Context, worker *driverWorker, command any) error {
	if ctx == nil {
		return errors.New("command context is required")
	}
	select {
	case worker.commands <- command:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-m.ctx.Done():
		return ErrManagerStopped
	}
}

func (w *driverWorker) run() {
	defer w.manager.wg.Done()
	if err := w.armRestoredTimers(); err != nil {
		w.ready <- err
		return
	}
	w.ready <- nil

	var driverTimerC, assignmentTimerC <-chan time.Time
	if w.driverTimer != nil {
		driverTimerC = w.driverTimer.C()
	}
	if w.assignmentTimer != nil {
		assignmentTimerC = w.assignmentTimer.C()
	}

	for {
		select {
		case <-w.manager.ctx.Done():
			w.stopTimers()
			return
		case rawCommand := <-w.commands:
			switch command := rawCommand.(type) {
			case assignCommand:
				disposition, err := w.assign(command.request)
				command.result <- assignResult{disposition: disposition, err: err}
			case confirmActionCommand:
				command.result <- w.confirmDriverAction()
			case reconcileCommand:
				command.result <- w.reconcile(command.runtime)
			}
			driverTimerC = timerChannel(w.driverTimer)
			assignmentTimerC = timerChannel(w.assignmentTimer)
		case <-driverTimerC:
			w.stopDriverTimer()
			driverTimerC = nil
			if err := w.planDriverAction(); err != nil {
				if !w.emit(DueEvent{DriverID: w.driverID, Kind: DriverActionFailed, Err: err}) {
					return
				}
				return
			}
			driverTimerC = timerChannel(w.driverTimer)
		case <-assignmentTimerC:
			request := *w.assignment
			w.stopAssignmentTimer()
			if !w.emit(DueEvent{
				DriverID:   w.driverID,
				Kind:       AssignmentCompletionDue,
				Deadline:   request.CompletionDueAt,
				Assignment: request,
			}) {
				return
			}
			assignmentTimerC = nil
		}
	}
}

func (w *driverWorker) emit(event DueEvent) bool {
	events := w.manager.driverEvents
	if event.Kind == AssignmentCompletionDue {
		events = w.manager.assignmentEvents
	}
	select {
	case events <- event:
		return true
	case <-w.manager.ctx.Done():
		return false
	}
}

func (w *driverWorker) assign(request delivery.AssignmentRequest) (AssignmentDisposition, error) {
	if w.assignment != nil {
		if sameAssignment(*w.assignment, request) {
			return AssignmentAlreadyScheduled, nil
		}
		if w.assignment.AssignmentID == request.AssignmentID {
			return 0, ErrAssignmentConflict
		}
		return 0, ErrDriverHasActiveAssignment
	}
	w.stopDriverTimer()
	copy := request
	w.assignment = &copy
	w.assignmentTimer = w.manager.timers.NewTimer(remaining(request.CompletionDueAt, w.manager.clock.Now()))
	metrics.AddActiveAssignmentTimers(1)
	return AssignmentScheduled, nil
}

func (w *driverWorker) armDriverTimer(deadline time.Time) error {
	if w.assignment != nil {
		return ErrDriverHasActiveAssignment
	}
	w.stopDriverTimer()
	w.snapshot = w.machine.Snapshot()
	w.driverTimer = w.manager.timers.NewTimer(remaining(deadline, w.manager.clock.Now()))
	metrics.AddActiveDriverTimers(1)
	return nil
}

func (w *driverWorker) confirmDriverAction() error {
	if err := w.machine.Confirm(); err != nil {
		return err
	}
	w.snapshot = w.machine.Snapshot()
	if w.assignment != nil {
		return nil
	}
	deadline, exists := w.machine.NextDeadline()
	if exists {
		return w.armDriverTimer(deadline)
	}
	return w.planDriverAction()
}

func (w *driverWorker) reconcile(runtime DriverRuntime) error {
	if runtime.Snapshot.DriverID != w.driverID {
		return errors.New("reconciled driver ID does not match worker")
	}
	if sameDriverState(w.snapshot, runtime.Snapshot) && sameAssignmentSnapshot(w.assignment, runtime.Assignment) {
		return nil
	}
	machine, err := NewMachine(runtime.Snapshot, w.manager.clock, w.machine.random)
	if err != nil {
		return fmt.Errorf("create machine for reconciled driver %q: %w", w.driverID, err)
	}
	w.stopTimers()
	w.snapshot = cloneSnapshot(runtime.Snapshot)
	w.machine = machine
	w.assignment = nil
	if runtime.Assignment != nil {
		w.assignment = assignmentRequest(*runtime.Assignment)
	}
	return w.armRestoredTimers()
}

func (w *driverWorker) armRestoredTimers() error {
	if w.assignment != nil {
		w.assignmentTimer = w.manager.timers.NewTimer(
			remaining(w.assignment.CompletionDueAt, w.manager.clock.Now()),
		)
		metrics.AddActiveAssignmentTimers(1)
		return nil
	}
	return w.planDriverAction()
}

func (w *driverWorker) planDriverAction() error {
	action, active, err := w.machine.NextAction()
	if err != nil {
		return err
	}
	if active {
		actionCopy := cloneAction(action)
		if !w.emit(DueEvent{DriverID: w.driverID, Kind: DriverActionDue, Action: &actionCopy}) {
			return ErrManagerStopped
		}
		return nil
	}
	if deadline, exists := w.machine.NextDeadline(); exists {
		return w.armDriverTimer(deadline)
	}
	return nil
}

func (w *driverWorker) stopTimers() {
	w.stopDriverTimer()
	w.stopAssignmentTimer()
}

func (w *driverWorker) stopDriverTimer() {
	if w.driverTimer != nil {
		w.driverTimer.Stop()
		w.driverTimer = nil
		metrics.AddActiveDriverTimers(-1)
	}
}

func (w *driverWorker) stopAssignmentTimer() {
	if w.assignmentTimer != nil {
		w.assignmentTimer.Stop()
		w.assignmentTimer = nil
		metrics.AddActiveAssignmentTimers(-1)
	}
}

func timerChannel(timer Timer) <-chan time.Time {
	if timer == nil {
		return nil
	}
	return timer.C()
}

func remaining(deadline, now time.Time) time.Duration {
	delay := deadline.Sub(now)
	if delay < 0 {
		return 0
	}
	return delay
}

func validateRuntime(runtime DriverRuntime) error {
	snapshot := runtime.Snapshot
	if snapshot.DriverID == "" {
		return errors.New("simulation driver ID is required")
	}
	if snapshot.StateVersion < 0 {
		return fmt.Errorf("simulation driver %q has a negative state version", snapshot.DriverID)
	}
	if !validState(snapshot.State) {
		return fmt.Errorf("simulation driver %q has invalid state %q", snapshot.DriverID, snapshot.State)
	}
	if snapshot.State == delivery.DriverStateGreen && snapshot.StateChangedAt.IsZero() {
		return fmt.Errorf("green simulation driver %q has no state changed time", snapshot.DriverID)
	}
	if snapshot.State == delivery.DriverStateYellow && runtime.Assignment == nil {
		return fmt.Errorf("yellow simulation driver %q has no active assignment", snapshot.DriverID)
	}
	if snapshot.State != delivery.DriverStateYellow && runtime.Assignment != nil {
		return fmt.Errorf("non-yellow simulation driver %q has an active assignment", snapshot.DriverID)
	}
	if runtime.Assignment == nil {
		if snapshot.ActiveAssignmentID != nil {
			return fmt.Errorf("simulation driver %q has an assignment ID without an assignment", snapshot.DriverID)
		}
		return nil
	}

	assignment := runtime.Assignment
	if assignment.AssignmentID == "" || assignment.OrderID == "" || assignment.DriverID == "" {
		return errors.New("simulation assignment identifiers are required")
	}
	if assignment.CompletionDueAt.IsZero() {
		return fmt.Errorf("simulation assignment %q has no completion deadline", assignment.AssignmentID)
	}
	if assignment.DriverID != snapshot.DriverID {
		return fmt.Errorf("simulation assignment %q references driver %q instead of %q",
			assignment.AssignmentID, assignment.DriverID, snapshot.DriverID)
	}
	if snapshot.ActiveAssignmentID == nil || *snapshot.ActiveAssignmentID != assignment.AssignmentID {
		return fmt.Errorf("simulation assignment %q does not match driver %q state",
			assignment.AssignmentID, snapshot.DriverID)
	}
	return nil
}

func cloneRuntime(runtime DriverRuntime) DriverRuntime {
	runtime.Snapshot = cloneSnapshot(runtime.Snapshot)
	if runtime.Assignment != nil {
		assignment := *runtime.Assignment
		runtime.Assignment = &assignment
	}
	return runtime
}

func validateAssignmentRequest(request delivery.AssignmentRequest) error {
	if request.AssignmentID == "" || request.OrderID == "" || request.DriverID == "" {
		return errors.New("assignment ID, order ID, and driver ID are required")
	}
	if request.CompletionDueAt.IsZero() {
		return errors.New("assignment completion deadline is required")
	}
	return nil
}

func assignmentRequest(assignment delivery.ActiveAssignment) *delivery.AssignmentRequest {
	return &delivery.AssignmentRequest{
		AssignmentID:    assignment.AssignmentID,
		OrderID:         assignment.OrderID,
		DriverID:        assignment.DriverID,
		CompletionDueAt: assignment.CompletionDueAt,
	}
}

func sameAssignment(left, right delivery.AssignmentRequest) bool {
	return left.AssignmentID == right.AssignmentID &&
		left.OrderID == right.OrderID &&
		left.DriverID == right.DriverID &&
		left.CompletionDueAt.Equal(right.CompletionDueAt)
}

func sameAssignmentSnapshot(left *delivery.AssignmentRequest, right *delivery.ActiveAssignment) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return left.AssignmentID == right.AssignmentID &&
		left.OrderID == right.OrderID &&
		left.DriverID == right.DriverID &&
		left.CompletionDueAt.Equal(right.CompletionDueAt)
}

func sameDriverState(left, right delivery.DriverSnapshot) bool {
	if left.DriverID != right.DriverID ||
		left.State != right.State ||
		left.StateVersion != right.StateVersion ||
		!left.StateChangedAt.Equal(right.StateChangedAt) ||
		!sameOptionalString(left.ActiveAssignmentID, right.ActiveAssignmentID) ||
		!sameOptionalTime(left.NextTransitionAt, right.NextTransitionAt) {
		return false
	}
	return true
}

func sameOptionalString(left, right *string) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

func sameOptionalTime(left, right *time.Time) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return left.Equal(*right)
}

type realTimerFactory struct{}

func (realTimerFactory) NewTimer(delay time.Duration) Timer {
	return realTimer{timer: time.NewTimer(delay)}
}

type realTimer struct {
	timer *time.Timer
}

func (t realTimer) C() <-chan time.Time {
	return t.timer.C
}

func (t realTimer) Stop() bool {
	return t.timer.Stop()
}
