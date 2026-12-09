package httpserver

import (
	"net/http"
	"net/http/httptest"
	"testing"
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
