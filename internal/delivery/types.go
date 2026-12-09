package delivery

import "time"

type DriverState string

const (
	DriverStateRed    DriverState = "RED"
	DriverStateGreen  DriverState = "GREEN"
	DriverStateYellow DriverState = "YELLOW"
)

type Snapshot struct {
	Drivers           []DriverSnapshot   `json:"drivers"`
	ActiveAssignments []ActiveAssignment `json:"activeAssignments"`
}

type DriverSnapshot struct {
	DriverID           string      `json:"driverId"`
	City               string      `json:"city"`
	State              DriverState `json:"state"`
	StateVersion       int64       `json:"stateVersion"`
	StateChangedAt     time.Time   `json:"stateChangedAt"`
	NextTransitionAt   *time.Time  `json:"nextTransitionAt"`
	ActiveAssignmentID *string     `json:"activeAssignmentId"`
}

type ActiveAssignment struct {
	AssignmentID    string    `json:"assignmentId"`
	OrderID         string    `json:"orderId"`
	DriverID        string    `json:"driverId"`
	CompletionDueAt time.Time `json:"completionDueAt"`
}

type AssignmentRequest struct {
	AssignmentID    string    `json:"assignmentId"`
	OrderID         string    `json:"orderId"`
	DriverID        string    `json:"driverId"`
	CompletionDueAt time.Time `json:"completionDueAt"`
}

type TransitionRequest struct {
	TransitionID         string      `json:"transitionId"`
	ExpectedState        DriverState `json:"expectedState"`
	ExpectedStateVersion int64       `json:"expectedStateVersion"`
	TargetState          DriverState `json:"targetState"`
	OccurredAt           time.Time   `json:"occurredAt"`
	NextTransitionAt     *time.Time  `json:"nextTransitionAt,omitempty"`
}

type DeadlineRequest struct {
	ExpectedStateVersion int64     `json:"expectedStateVersion"`
	Deadline             time.Time `json:"deadline"`
}

type CompletionRequest struct {
	CompletionEventID string    `json:"completionEventId"`
	CompletedAt       time.Time `json:"completedAt"`
}

type CommandResponse struct {
	Outcome string `json:"outcome"`
}
