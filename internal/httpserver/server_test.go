package httpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Mak-Sins/courier-simulation/internal/delivery"
	"github.com/Mak-Sins/courier-simulation/internal/simulation"
)

func TestLivenessEndpoint(t *testing.T) {
	server := New(":8090")
	request := httptest.NewRequest(http.MethodGet, "/health/live", nil)
	response := httptest.NewRecorder()

	server.Handler().ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusOK)
	}
	if response.Body.String() != "alive\n" {
		t.Errorf("body = %q, want %q", response.Body.String(), "alive\n")
	}
}

func TestReadinessRequiresSuccessfulSnapshotReconciliation(t *testing.T) {
	server := New(":8090")
	request := httptest.NewRequest(http.MethodGet, "/health/ready", nil)
	response := httptest.NewRecorder()

	server.Handler().ServeHTTP(response, request)

	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status before reconciliation = %d, want %d", response.Code, http.StatusServiceUnavailable)
	}

	server.SetReady(true)
	response = httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status after reconciliation = %d, want %d", response.Code, http.StatusOK)
	}

	server.SetReady(false)
	response = httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)

	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status after reconciliation is invalidated = %d, want %d", response.Code, http.StatusServiceUnavailable)
	}
}

func TestAssignmentReturnsAcceptedBeforeCompletionDeadline(t *testing.T) {
	now := time.Now()
	manager, err := simulation.NewManager(context.Background(), []simulation.DriverRuntime{{
		Snapshot: delivery.DriverSnapshot{
			DriverID:       "driver-01",
			State:          delivery.DriverStateGreen,
			StateVersion:   1,
			StateChangedAt: now,
		},
	}}, simulation.ManagerOptions{})
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	defer manager.Close()

	server := New(":8090")
	server.SetAssignmentService(manager)
	requestBody, err := json.Marshal(delivery.AssignmentRequest{
		AssignmentID:    "assignment-01",
		OrderID:         "order-01",
		DriverID:        "driver-01",
		CompletionDueAt: now.Add(10 * time.Second),
	})
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	request := httptest.NewRequest(http.MethodPost, "/internal/v1/assignments", strings.NewReader(string(requestBody)))
	response := httptest.NewRecorder()
	completed := make(chan struct{})
	go func() {
		server.Handler().ServeHTTP(response, request)
		close(completed)
	}()

	select {
	case <-completed:
	case <-time.After(time.Second):
		t.Fatal("assignment HTTP request waited for the simulated completion deadline")
	}
	if response.Code != http.StatusAccepted {
		t.Fatalf("assignment status = %d, want %d; body = %q",
			response.Code, http.StatusAccepted, response.Body.String())
	}
}

func TestAssignmentRejectsMalformedRequestsAndConflicts(t *testing.T) {
	server := New(":8090")
	server.SetAssignmentService(&stubAssignmentService{
		disposition: simulation.AssignmentAlreadyScheduled,
		err:         simulation.ErrAssignmentConflict,
	})

	malformed := httptest.NewRequest(
		http.MethodPost,
		"/internal/v1/assignments",
		strings.NewReader(`{"assignmentId":`),
	)
	malformedResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(malformedResponse, malformed)
	if malformedResponse.Code != http.StatusBadRequest {
		t.Errorf("malformed request status = %d, want %d", malformedResponse.Code, http.StatusBadRequest)
	}

	body := `{"assignmentId":"assignment-01","orderId":"order-01","driverId":"driver-01","completionDueAt":"2026-12-09T12:00:00Z"}`
	conflict := httptest.NewRequest(http.MethodPost, "/internal/v1/assignments", strings.NewReader(body))
	conflictResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(conflictResponse, conflict)
	if conflictResponse.Code != http.StatusConflict {
		t.Errorf("conflicting assignment status = %d, want %d", conflictResponse.Code, http.StatusConflict)
	}
}

func TestAssignmentReturnsServiceUnavailableUntilConfigured(t *testing.T) {
	server := New(":8090")
	request := httptest.NewRequest(http.MethodPost, "/internal/v1/assignments", strings.NewReader(
		`{"assignmentId":"assignment-01","orderId":"order-01","driverId":"driver-01","completionDueAt":"2026-12-09T12:00:00Z"}`,
	))
	response := httptest.NewRecorder()

	server.Handler().ServeHTTP(response, request)

	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status without assignment service = %d, want %d", response.Code, http.StatusServiceUnavailable)
	}
}

func TestMetricsEndpointExposesNoIdentifierLabels(t *testing.T) {
	server := New(":8090")
	server.SetReady(true)
	request := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	response := httptest.NewRecorder()

	server.Handler().ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("metrics status = %d, want %d", response.Code, http.StatusOK)
	}
	body := response.Body.String()
	for _, name := range []string{
		"courier_simulator_ready",
		"courier_simulator_last_progress_timestamp_seconds",
		"courier_simulator_active_driver_goroutines",
		"courier_simulator_transitions_total",
		"courier_simulator_active_assignment_timers",
		"courier_simulator_http_requests_total",
		"courier_simulator_delivery_retries_total",
	} {
		if !strings.Contains(body, name) {
			t.Errorf("metrics body does not expose %s", name)
		}
	}
	for _, forbidden := range []string{"assignmentId=", "orderId=", "driverId=", "assignment_id="} {
		if strings.Contains(body, forbidden) {
			t.Errorf("metrics body contains identifier label %q", forbidden)
		}
	}
}

type stubAssignmentService struct {
	disposition simulation.AssignmentDisposition
	err         error
}

func (s *stubAssignmentService) Assign(
	context.Context,
	delivery.AssignmentRequest,
) (simulation.AssignmentDisposition, error) {
	return s.disposition, s.err
}
