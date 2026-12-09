package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func TestGetSnapshotUsesDeliveryContract(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %q, want %q", r.Method, http.MethodGet)
		}
		if r.URL.Path != "/internal/v1/courier/snapshot" {
			t.Errorf("path = %q, want %q", r.URL.Path, "/internal/v1/courier/snapshot")
		}
		_, _ = io.WriteString(w, `{
			"drivers": [
				{
					"driverId": "driver-01",
					"city": "Beograd",
					"state": "YELLOW",
					"stateVersion": 4,
					"stateChangedAt": "2026-12-08T10:00:00Z",
					"nextTransitionAt": "2026-12-08T10:00:30Z",
					"activeAssignmentId": "assignment-01"
				},
				{
					"driverId": "driver-02",
					"city": "Novi Sad",
					"state": "RED",
					"stateVersion": 1,
					"stateChangedAt": "2026-12-08T09:00:00Z",
					"nextTransitionAt": null,
					"activeAssignmentId": null
				}
			],
			"activeAssignments": [
				{
					"assignmentId": "assignment-01",
					"orderId": "order-01",
					"driverId": "driver-01",
					"completionDueAt": "2026-12-08T10:00:30Z"
				}
			]
		}`)
	}))
	defer server.Close()

	client := newTestClient(t, server.URL, time.Second, time.Second)
	snapshot, err := client.GetSnapshot(context.Background())
	if err != nil {
		t.Fatalf("GetSnapshot() error = %v", err)
	}

	if len(snapshot.Drivers) != 2 {
		t.Fatalf("len(Drivers) = %d, want 2", len(snapshot.Drivers))
	}
	driver := snapshot.Drivers[0]
	if driver.DriverID != "driver-01" || driver.City != "Beograd" || driver.State != DriverStateYellow || driver.StateVersion != 4 {
		t.Errorf("first driver = %+v, want driver-01/Beograd/YELLOW/version 4", driver)
	}
	if driver.NextTransitionAt == nil || !driver.NextTransitionAt.Equal(time.Date(2026, 12, 8, 10, 0, 30, 0, time.UTC)) {
		t.Errorf("first driver NextTransitionAt = %v, want 2026-12-08T10:00:30Z", driver.NextTransitionAt)
	}
	if driver.ActiveAssignmentID == nil || *driver.ActiveAssignmentID != "assignment-01" {
		t.Errorf("first driver ActiveAssignmentID = %v, want assignment-01", driver.ActiveAssignmentID)
	}
	if snapshot.Drivers[1].NextTransitionAt != nil || snapshot.Drivers[1].ActiveAssignmentID != nil {
		t.Errorf("nullable snapshot fields were not decoded: %+v", snapshot.Drivers[1])
	}
	if len(snapshot.ActiveAssignments) != 1 {
		t.Fatalf("len(ActiveAssignments) = %d, want 1", len(snapshot.ActiveAssignments))
	}
	assignment := snapshot.ActiveAssignments[0]
	if assignment.AssignmentID != "assignment-01" || assignment.OrderID != "order-01" || assignment.DriverID != "driver-01" {
		t.Errorf("active assignment = %+v, want assignment-01/order-01/driver-01", assignment)
	}
	if !assignment.CompletionDueAt.Equal(time.Date(2026, 12, 8, 10, 0, 30, 0, time.UTC)) {
		t.Errorf("CompletionDueAt = %s, want 2026-12-08T10:00:30Z", assignment.CompletionDueAt)
	}
}

func TestCommandMethodsUseDeliveryPathsAndPayloads(t *testing.T) {
	occurredAt := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	nextTransitionAt := time.Date(2026, 12, 8, 10, 1, 0, 0, time.UTC)
	deadline := nextTransitionAt
	completedAt := time.Date(2026, 12, 8, 10, 0, 30, 0, time.UTC)

	tests := []struct {
		name     string
		method   string
		path     string
		wantBody string
		call     func(*Client) (CommandResponse, error)
	}{
		{
			name:   "driver transition",
			method: http.MethodPost,
			path:   "/internal/v1/drivers/driver-01/transitions",
			wantBody: `{"transitionId":"transition-01","expectedState":"RED","expectedStateVersion":3,` +
				`"targetState":"GREEN","occurredAt":"2026-12-08T10:00:00Z","nextTransitionAt":"2026-12-08T10:01:00Z"}`,
			call: func(client *Client) (CommandResponse, error) {
				return client.ApplyTransition(context.Background(), "driver-01", TransitionRequest{
					TransitionID:         "transition-01",
					ExpectedState:        DriverStateRed,
					ExpectedStateVersion: 3,
					TargetState:          DriverStateGreen,
					OccurredAt:           occurredAt,
					NextTransitionAt:     &nextTransitionAt,
				})
			},
		},
		{
			name:     "simulation deadline",
			method:   http.MethodPut,
			path:     "/internal/v1/drivers/driver-02/simulation-deadline",
			wantBody: `{"expectedStateVersion":4,"deadline":"2026-12-08T10:01:00Z"}`,
			call: func(client *Client) (CommandResponse, error) {
				return client.ScheduleDeadline(context.Background(), "driver-02", DeadlineRequest{
					ExpectedStateVersion: 4,
					Deadline:             deadline,
				})
			},
		},
		{
			name:     "assignment completion",
			method:   http.MethodPost,
			path:     "/internal/v1/assignments/assignment-01/complete",
			wantBody: `{"completionEventId":"completion-01","completedAt":"2026-12-08T10:00:30Z"}`,
			call: func(client *Client) (CommandResponse, error) {
				return client.CompleteAssignment(context.Background(), "assignment-01", CompletionRequest{
					CompletionEventID: "completion-01",
					CompletedAt:       completedAt,
				})
			},
		},
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var test *struct {
			method   string
			path     string
			wantBody string
		}
		for i := range tests {
			if tests[i].path == r.URL.Path {
				test = &struct {
					method   string
					path     string
					wantBody string
				}{tests[i].method, tests[i].path, tests[i].wantBody}
				break
			}
		}
		if test == nil {
			http.NotFound(w, r)
			return
		}
		if r.Method != test.method {
			t.Errorf("%s method = %q, want %q", test.path, r.Method, test.method)
		}
		if r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("%s Content-Type = %q, want application/json", test.path, r.Header.Get("Content-Type"))
		}
		gotBody, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read %s body: %v", test.path, err)
		}
		if string(gotBody) != test.wantBody {
			t.Errorf("%s body = %s, want %s", test.path, gotBody, test.wantBody)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"outcome":"APPLIED"}`)
	}))
	defer server.Close()

	client := newTestClient(t, server.URL, time.Second, time.Second)
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			response, err := test.call(client)
			if err != nil {
				t.Fatalf("command error = %v", err)
			}
			if response.Outcome != "APPLIED" {
				t.Errorf("Outcome = %q, want APPLIED", response.Outcome)
			}
		})
	}
}

func TestAssignmentRequestUsesDeliveryPayloadShape(t *testing.T) {
	request := AssignmentRequest{
		AssignmentID:    "assignment-01",
		OrderID:         "order-01",
		DriverID:        "driver-01",
		CompletionDueAt: time.Date(2026, 12, 8, 10, 0, 30, 0, time.UTC),
	}
	got, err := json.Marshal(request)
	if err != nil {
		t.Fatalf("marshal assignment request: %v", err)
	}
	want := `{"assignmentId":"assignment-01","orderId":"order-01","driverId":"driver-01","completionDueAt":"2026-12-08T10:00:30Z"}`
	if string(got) != want {
		t.Errorf("assignment JSON = %s, want %s", got, want)
	}
}

func TestCommandMethodsSurfaceDeliveryResponseCodes(t *testing.T) {
	tests := []struct {
		statusCode int
		outcome    string
	}{
		{http.StatusNotFound, "UNKNOWN_DRIVER"},
		{http.StatusConflict, "STALE"},
		{http.StatusUnprocessableEntity, "REJECTED"},
		{http.StatusInternalServerError, ""},
	}
	for _, test := range tests {
		t.Run(fmt.Sprintf("status_%d", test.statusCode), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(test.statusCode)
				if test.outcome != "" {
					_, _ = fmt.Fprintf(w, `{"outcome":%q}`, test.outcome)
					return
				}
				_, _ = io.WriteString(w, `{"message":"temporary failure"}`)
			}))
			defer server.Close()

			client := newTestClient(t, server.URL, time.Second, time.Second)
			_, err := client.ApplyTransition(context.Background(), "driver-01", TransitionRequest{
				TransitionID:         "transition-01",
				ExpectedState:        DriverStateRed,
				ExpectedStateVersion: 0,
				TargetState:          DriverStateGreen,
				OccurredAt:           time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC),
			})
			if err == nil {
				t.Fatal("command error = nil, want HTTP error")
			}
			var httpError *HTTPError
			if !errors.As(err, &httpError) {
				t.Fatalf("error type = %T, want *HTTPError", err)
			}
			if httpError.StatusCode != test.statusCode {
				t.Errorf("StatusCode = %d, want %d", httpError.StatusCode, test.statusCode)
			}
			if httpError.Outcome != test.outcome {
				t.Errorf("Outcome = %q, want %q", httpError.Outcome, test.outcome)
			}
		})
	}
}

func TestClientResponseTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(100 * time.Millisecond)
		_, _ = io.WriteString(w, `{"drivers":[],"activeAssignments":[]}`)
	}))
	defer server.Close()

	client := newTestClient(t, server.URL, time.Second, 20*time.Millisecond)
	_, err := client.GetSnapshot(context.Background())
	if err == nil {
		t.Fatal("GetSnapshot() error = nil, want response timeout")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("GetSnapshot() error = %v, want context deadline exceeded", err)
	}
}

func newTestClient(t *testing.T, baseURL string, connectTimeout, responseTimeout time.Duration) *Client {
	t.Helper()
	parsedURL, err := url.Parse(baseURL)
	if err != nil {
		t.Fatalf("parse test server URL: %v", err)
	}
	client, err := NewClient(parsedURL, connectTimeout, responseTimeout)
	if err != nil {
		t.Fatalf("NewClient(): %v", err)
	}
	return client
}
