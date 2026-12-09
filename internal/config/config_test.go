package config

import (
	"net/url"
	"testing"
	"time"
)

func TestLoadUsesDefaults(t *testing.T) {
	got, err := load(emptyLookup)
	if err != nil {
		t.Fatalf("load defaults: %v", err)
	}

	if got.ListenAddress != ":8090" {
		t.Errorf("ListenAddress = %q, want %q", got.ListenAddress, ":8090")
	}
	if got.DeliveryURL.String() != "http://localhost:8080" {
		t.Errorf("DeliveryURL = %q, want %q", got.DeliveryURL, "http://localhost:8080")
	}
	if got.ConnectTimeout != 2*time.Second {
		t.Errorf("ConnectTimeout = %s, want 2s", got.ConnectTimeout)
	}
	if got.ResponseTimeout != 5*time.Second {
		t.Errorf("ResponseTimeout = %s, want 5s", got.ResponseTimeout)
	}
	if got.RetryMaxAttempts != 5 {
		t.Errorf("RetryMaxAttempts = %d, want 5", got.RetryMaxAttempts)
	}
	if got.RetryInitialBackoff != time.Second {
		t.Errorf("RetryInitialBackoff = %s, want 1s", got.RetryInitialBackoff)
	}
	if got.RetryMaxBackoff != 30*time.Second {
		t.Errorf("RetryMaxBackoff = %s, want 30s", got.RetryMaxBackoff)
	}
}

func TestLoadReadsOverrides(t *testing.T) {
	values := map[string]string{
		"COURIER_LISTEN_ADDRESS":         "127.0.0.1:9000",
		"DELIVERY_BASE_URL":              "https://delivery.example.test/api",
		"DELIVERY_CONNECT_TIMEOUT":       "3s",
		"DELIVERY_RESPONSE_TIMEOUT":      "8s",
		"DELIVERY_RETRY_MAX_ATTEMPTS":    "7",
		"DELIVERY_RETRY_INITIAL_BACKOFF": "2s",
		"DELIVERY_RETRY_MAX_BACKOFF":     "1m",
	}

	got, err := load(mapLookup(values))
	if err != nil {
		t.Fatalf("load overrides: %v", err)
	}

	wantURL, _ := url.Parse(values["DELIVERY_BASE_URL"])
	if got.ListenAddress != values["COURIER_LISTEN_ADDRESS"] {
		t.Errorf("ListenAddress = %q, want %q", got.ListenAddress, values["COURIER_LISTEN_ADDRESS"])
	}
	if got.DeliveryURL.String() != wantURL.String() {
		t.Errorf("DeliveryURL = %q, want %q", got.DeliveryURL, wantURL)
	}
	if got.ConnectTimeout != 3*time.Second {
		t.Errorf("ConnectTimeout = %s, want 3s", got.ConnectTimeout)
	}
	if got.ResponseTimeout != 8*time.Second {
		t.Errorf("ResponseTimeout = %s, want 8s", got.ResponseTimeout)
	}
	if got.RetryMaxAttempts != 7 {
		t.Errorf("RetryMaxAttempts = %d, want 7", got.RetryMaxAttempts)
	}
	if got.RetryInitialBackoff != 2*time.Second {
		t.Errorf("RetryInitialBackoff = %s, want 2s", got.RetryInitialBackoff)
	}
	if got.RetryMaxBackoff != time.Minute {
		t.Errorf("RetryMaxBackoff = %s, want 1m", got.RetryMaxBackoff)
	}
}

func TestLoadRejectsInvalidConfiguration(t *testing.T) {
	tests := []struct {
		name   string
		values map[string]string
	}{
		{
			name:   "delivery URL must use HTTP",
			values: map[string]string{"DELIVERY_BASE_URL": "ftp://delivery.example.test"},
		},
		{
			name:   "listen address must include a valid port",
			values: map[string]string{"COURIER_LISTEN_ADDRESS": "localhost"},
		},
		{
			name:   "connect timeout must be positive",
			values: map[string]string{"DELIVERY_CONNECT_TIMEOUT": "0s"},
		},
		{
			name:   "retry attempts must be positive",
			values: map[string]string{"DELIVERY_RETRY_MAX_ATTEMPTS": "0"},
		},
		{
			name: "initial backoff must not exceed maximum",
			values: map[string]string{
				"DELIVERY_RETRY_INITIAL_BACKOFF": "31s",
				"DELIVERY_RETRY_MAX_BACKOFF":     "30s",
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := load(mapLookup(test.values))
			if err == nil {
				t.Fatal("load returned no error for invalid configuration")
			}
		})
	}
}

func emptyLookup(string) (string, bool) {
	return "", false
}

func mapLookup(values map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		value, ok := values[name]
		return value, ok
	}
}
