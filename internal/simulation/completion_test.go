package simulation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/Mak-Sins/courier-simulation/internal/delivery"
)

func TestCompletionProcessorRetriesStableCallbackAndReconcilesDriver(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	clock := &fakeClock{now: now}
	timers := &manualTimerFactory{clock: clock}
	assignment := delivery.ActiveAssignment{
		AssignmentID:    "assignment-01",
		OrderID:         "order-01",
		DriverID:        "driver-01",
		CompletionDueAt: now.Add(25 * time.Second),
	}
	assignmentID := assignment.AssignmentID
	manager, err := NewManager(context.Background(), []DriverRuntime{{
		Snapshot: delivery.DriverSnapshot{
			DriverID:           assignment.DriverID,
			State:              delivery.DriverStateYellow,
			StateVersion:       4,
			ActiveAssignmentID: &assignmentID,
		},
		Assignment: &assignment,
	}}, ManagerOptions{Clock: clock, TimerFactory: timers})
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	defer manager.Close()

	var mu sync.Mutex
	var completionBodies [][]byte
	completionCalls := 0
	snapshotCalls := 0
	snapshotRead := make(chan struct{}, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/internal/v1/assignments/assignment-01/complete":
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read completion request: %v", err)
				http.Error(w, "read error", http.StatusBadRequest)
				return
			}
			mu.Lock()
			completionCalls++
			attempt := completionCalls
			completionBodies = append(completionBodies, body)
			mu.Unlock()

			if attempt == 1 {
				http.Error(w, "temporary failure", http.StatusServiceUnavailable)
				return
			}
			outcome := "COMPLETED"
			if attempt > 2 {
				outcome = "ALREADY_COMPLETED"
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(delivery.CommandResponse{Outcome: outcome})
		case r.Method == http.MethodGet && r.URL.Path == "/internal/v1/courier/snapshot":
			mu.Lock()
			snapshotCalls++
			mu.Unlock()
			snapshotRead <- struct{}{}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(delivery.Snapshot{
				Drivers: []delivery.DriverSnapshot{{
					DriverID:       assignment.DriverID,
					State:          delivery.DriverStateGreen,
					StateVersion:   5,
					StateChangedAt: assignment.CompletionDueAt,
				}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	baseURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("url.Parse() error = %v", err)
	}
	client, err := delivery.NewClient(baseURL, time.Second, time.Second)
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	retryingClient, err := delivery.NewRetryingClient(client, delivery.RetryPolicy{
		MaxAttempts:    3,
		InitialBackoff: time.Millisecond,
		MaxBackoff:     2 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewRetryingClient() error = %v", err)
	}
	processor, err := NewCompletionProcessor(manager, retryingClient)
	if err != nil {
		t.Fatalf("NewCompletionProcessor() error = %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	runResult := make(chan error, 1)
	go func() {
		runResult <- processor.Run(ctx)
	}()
	progressBefore := lastProgressTimestamp(t)
	time.Sleep(time.Millisecond)
	timers.timer(0).fire()
	select {
	case <-snapshotRead:
	case <-time.After(time.Second):
		cancel()
		t.Fatal("completion event did not reach Delivery")
	}
	if progressAfter := lastProgressTimestamp(t); progressAfter <= progressBefore {
		cancel()
		t.Fatalf("progress timestamp after accepted completion = %v, want later than %v",
			progressAfter, progressBefore)
	}

	event := DueEvent{
		DriverID: assignment.DriverID,
		Kind:     AssignmentCompletionDue,
		Deadline: assignment.CompletionDueAt,
		Assignment: delivery.AssignmentRequest{
			AssignmentID:    assignment.AssignmentID,
			OrderID:         assignment.OrderID,
			DriverID:        assignment.DriverID,
			CompletionDueAt: assignment.CompletionDueAt,
		},
	}
	if err := processor.Process(context.Background(), event); err != nil {
		t.Fatalf("duplicate Process() error = %v", err)
	}
	select {
	case <-snapshotRead:
	case <-time.After(time.Second):
		t.Fatal("duplicate completion callback did not refresh the Delivery snapshot")
	}

	cancel()
	if err := <-runResult; err != nil {
		t.Fatalf("CompletionProcessor.Run() error = %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if completionCalls != 3 {
		t.Fatalf("completion requests = %d, want one failed attempt, one success, and one harmless duplicate", completionCalls)
	}
	if snapshotCalls != 2 {
		t.Fatalf("snapshot requests = %d, want one refresh after each successful callback", snapshotCalls)
	}
	if len(completionBodies) != 3 ||
		!bytes.Equal(completionBodies[0], completionBodies[1]) ||
		!bytes.Equal(completionBodies[1], completionBodies[2]) {
		t.Fatalf("completion retry bodies differ: %q", completionBodies)
	}
	var request delivery.CompletionRequest
	if err := json.Unmarshal(completionBodies[0], &request); err != nil {
		t.Fatalf("decode completion request: %v", err)
	}
	if request.CompletionEventID != delivery.StableCompletionEventID(assignment.AssignmentID) ||
		!request.CompletedAt.Equal(assignment.CompletionDueAt.Truncate(time.Millisecond)) {
		t.Errorf("completion request = %+v, want stable event ID and persisted deadline", request)
	}
}

func TestFailedCompletionDoesNotUpdateProgress(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	assignment := delivery.ActiveAssignment{
		AssignmentID:    "assignment-error",
		OrderID:         "order-error",
		DriverID:        "driver-error",
		CompletionDueAt: now.Add(time.Second),
	}
	assignmentID := assignment.AssignmentID
	clock := &fakeClock{now: now}
	manager, err := NewManager(context.Background(), []DriverRuntime{{
		Snapshot: delivery.DriverSnapshot{
			DriverID:           assignment.DriverID,
			State:              delivery.DriverStateYellow,
			StateVersion:       1,
			ActiveAssignmentID: &assignmentID,
		},
		Assignment: &assignment,
	}}, ManagerOptions{Clock: clock, TimerFactory: &manualTimerFactory{clock: clock}})
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	defer manager.Close()

	processor, err := NewCompletionProcessor(manager, failedCompletionAPI{})
	if err != nil {
		t.Fatalf("NewCompletionProcessor() error = %v", err)
	}
	event := DueEvent{
		DriverID:   assignment.DriverID,
		Kind:       AssignmentCompletionDue,
		Deadline:   assignment.CompletionDueAt,
		Assignment: delivery.AssignmentRequest(assignment),
	}

	progressBefore := lastProgressTimestamp(t)
	if err := processor.Process(context.Background(), event); err == nil {
		t.Fatal("Process(failed completion) error = nil, want an error")
	}
	if progressAfter := lastProgressTimestamp(t); progressAfter != progressBefore {
		t.Fatalf("progress timestamp after failed completion = %v, want unchanged %v",
			progressAfter, progressBefore)
	}
}

type failedCompletionAPI struct{}

func (failedCompletionAPI) CompleteAssignment(
	context.Context,
	string,
	delivery.CompletionRequest,
) (delivery.CommandResponse, error) {
	return delivery.CommandResponse{}, errors.New("Delivery unavailable")
}

func (failedCompletionAPI) GetSnapshot(context.Context) (delivery.Snapshot, error) {
	return delivery.Snapshot{}, errors.New("snapshot should not be requested after a failed completion")
}
