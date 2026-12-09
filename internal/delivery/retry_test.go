package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestRetryingClientReusesTransitionIDAndPayloadAfterTimeout(t *testing.T) {
	var calls atomic.Int32
	firstRequestReceived := make(chan struct{})
	requestBodies := make(chan []byte, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read transition request: %v", err)
		}
		requestBodies <- append([]byte(nil), body...)
		if calls.Add(1) == 1 {
			close(firstRequestReceived)
			time.Sleep(100 * time.Millisecond)
			_, _ = io.WriteString(w, `{"outcome":"APPLIED"}`)
			return
		}
		_, _ = io.WriteString(w, `{"outcome":"IDEMPOTENT_REPLAY"}`)
	}))
	defer server.Close()

	client := newTestClient(t, server.URL, time.Second, 25*time.Millisecond)
	retryingClient, err := NewRetryingClient(client, RetryPolicy{
		MaxAttempts:    2,
		InitialBackoff: time.Millisecond,
		MaxBackoff:     time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewRetryingClient(): %v", err)
	}

	occurredAt := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	nextTransitionAt := occurredAt.Add(time.Minute)
	request := TransitionRequest{
		TransitionID:         StableTransitionID("driver-01", DriverStateRed, 3, DriverStateGreen, occurredAt),
		ExpectedState:        DriverStateRed,
		ExpectedStateVersion: 3,
		TargetState:          DriverStateGreen,
		OccurredAt:           occurredAt,
		NextTransitionAt:     &nextTransitionAt,
	}
	result := make(chan struct {
		response CommandResponse
		err      error
	}, 1)
	go func() {
		response, err := retryingClient.ApplyTransition(context.Background(), "driver-01", request)
		result <- struct {
			response CommandResponse
			err      error
		}{response, err}
	}()

	<-firstRequestReceived
	nextTransitionAt = nextTransitionAt.Add(time.Hour)
	got := <-result
	if got.err != nil {
		t.Fatalf("ApplyTransition() error = %v", got.err)
	}
	if got.response.Outcome != "IDEMPOTENT_REPLAY" {
		t.Errorf("Outcome = %q, want IDEMPOTENT_REPLAY", got.response.Outcome)
	}
	if calls.Load() != 2 {
		t.Fatalf("request count = %d, want 2", calls.Load())
	}

	firstBody := <-requestBodies
	secondBody := <-requestBodies
	if !bytes.Equal(firstBody, secondBody) {
		t.Errorf("retry body = %s, first body = %s; want identical payloads", secondBody, firstBody)
	}
	var retriedRequest TransitionRequest
	if err := json.Unmarshal(secondBody, &retriedRequest); err != nil {
		t.Fatalf("decode retry body: %v", err)
	}
	if retriedRequest.TransitionID != request.TransitionID {
		t.Errorf("retry transition ID = %q, want %q", retriedRequest.TransitionID, request.TransitionID)
	}
	if retriedRequest.NextTransitionAt == nil || !retriedRequest.NextTransitionAt.Equal(occurredAt.Add(time.Minute)) {
		t.Errorf("retry next deadline = %v, want original deadline %s", retriedRequest.NextTransitionAt, occurredAt.Add(time.Minute))
	}
}

func TestRetryingClientReusesCompletionEventIDAndPayloadAfterTimeout(t *testing.T) {
	var calls atomic.Int32
	requestBodies := make(chan []byte, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read completion request: %v", err)
		}
		requestBodies <- append([]byte(nil), body...)
		if calls.Add(1) == 1 {
			time.Sleep(100 * time.Millisecond)
			_, _ = io.WriteString(w, `{"outcome":"COMPLETED"}`)
			return
		}
		_, _ = io.WriteString(w, `{"outcome":"ALREADY_COMPLETED"}`)
	}))
	defer server.Close()

	client := newTestClient(t, server.URL, time.Second, 25*time.Millisecond)
	retryingClient, err := NewRetryingClient(client, RetryPolicy{
		MaxAttempts:    2,
		InitialBackoff: time.Millisecond,
		MaxBackoff:     time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewRetryingClient(): %v", err)
	}

	request := CompletionRequest{
		CompletionEventID: StableCompletionEventID("assignment-01"),
		CompletedAt:       time.Date(2026, 12, 8, 10, 0, 30, 0, time.UTC),
	}
	response, err := retryingClient.CompleteAssignment(context.Background(), "assignment-01", request)
	if err != nil {
		t.Fatalf("CompleteAssignment() error = %v", err)
	}
	if response.Outcome != "ALREADY_COMPLETED" {
		t.Errorf("Outcome = %q, want ALREADY_COMPLETED", response.Outcome)
	}
	if calls.Load() != 2 {
		t.Fatalf("request count = %d, want 2", calls.Load())
	}
	firstBody := <-requestBodies
	secondBody := <-requestBodies
	if !bytes.Equal(firstBody, secondBody) {
		t.Errorf("retry body = %s, first body = %s; want identical payloads", secondBody, firstBody)
	}
	var retriedRequest CompletionRequest
	if err := json.Unmarshal(secondBody, &retriedRequest); err != nil {
		t.Fatalf("decode retry body: %v", err)
	}
	if retriedRequest.CompletionEventID != request.CompletionEventID ||
		retriedRequest.CompletedAt != request.CompletedAt {
		t.Errorf("retry completion request = %+v, want %+v", retriedRequest, request)
	}
}

func TestRetryingClientCapsRetriesForServerErrors(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, `{"outcome":"UNAVAILABLE"}`)
	}))
	defer server.Close()

	client := newTestClient(t, server.URL, time.Second, time.Second)
	retryingClient, err := NewRetryingClient(client, RetryPolicy{
		MaxAttempts:    3,
		InitialBackoff: time.Millisecond,
		MaxBackoff:     2 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewRetryingClient(): %v", err)
	}

	_, err = retryingClient.GetSnapshot(context.Background())
	if err == nil {
		t.Fatal("GetSnapshot() error = nil, want service unavailable")
	}
	if calls.Load() != 3 {
		t.Errorf("request count = %d, want bounded count 3", calls.Load())
	}
}

func TestRetryingClientDoesNotRetryStaleConflict(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"outcome":"STALE"}`)
	}))
	defer server.Close()

	client := newTestClient(t, server.URL, time.Second, time.Second)
	retryingClient, err := NewRetryingClient(client, RetryPolicy{
		MaxAttempts:    3,
		InitialBackoff: time.Millisecond,
		MaxBackoff:     2 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewRetryingClient(): %v", err)
	}

	_, err = retryingClient.ApplyTransition(context.Background(), "driver-01", TransitionRequest{
		TransitionID:         "transition-01",
		ExpectedState:        DriverStateRed,
		ExpectedStateVersion: 0,
		TargetState:          DriverStateGreen,
		OccurredAt:           time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC),
	})
	if err == nil {
		t.Fatal("ApplyTransition() error = nil, want stale conflict")
	}
	if calls.Load() != 1 {
		t.Errorf("request count = %d, want 1 for non-transient conflict", calls.Load())
	}
}

func TestNextBackoffDoublesAndCaps(t *testing.T) {
	tests := []struct {
		current  time.Duration
		maximum  time.Duration
		expected time.Duration
	}{
		{time.Second, 8 * time.Second, 2 * time.Second},
		{4 * time.Second, 8 * time.Second, 8 * time.Second},
		{5 * time.Second, 8 * time.Second, 8 * time.Second},
	}
	for _, test := range tests {
		t.Run(fmt.Sprintf("%s_to_%s", test.current, test.expected), func(t *testing.T) {
			if got := nextBackoff(test.current, test.maximum); got != test.expected {
				t.Errorf("nextBackoff(%s, %s) = %s, want %s",
					test.current, test.maximum, got, test.expected)
			}
		})
	}
}
