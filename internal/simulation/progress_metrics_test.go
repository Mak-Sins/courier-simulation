package simulation

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/Mak-Sins/courier-simulation/internal/metrics"
)

func lastProgressTimestamp(t *testing.T) float64 {
	t.Helper()

	response := httptest.NewRecorder()
	metrics.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("metrics status = %d, want %d", response.Code, http.StatusOK)
	}

	const metricName = "courier_simulator_last_progress_timestamp_seconds"
	for _, line := range strings.Split(response.Body.String(), "\n") {
		if !strings.HasPrefix(line, metricName+" ") {
			continue
		}
		value, err := strconv.ParseFloat(strings.TrimPrefix(line, metricName+" "), 64)
		if err != nil {
			t.Fatalf("parse %s value: %v", metricName, err)
		}
		return value
	}
	t.Fatalf("metrics output does not contain %s", metricName)
	return 0
}
