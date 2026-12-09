package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	ListenAddress       string
	DeliveryURL         *url.URL
	ConnectTimeout      time.Duration
	ResponseTimeout     time.Duration
	RetryMaxAttempts    int
	RetryInitialBackoff time.Duration
	RetryMaxBackoff     time.Duration
}

func Load() (Config, error) {
	return load(os.LookupEnv)
}

func load(lookup func(string) (string, bool)) (Config, error) {
	listenAddress, err := stringValue(lookup, "COURIER_LISTEN_ADDRESS", ":8090")
	if err != nil {
		return Config{}, err
	}
	if err := validateListenAddress(listenAddress); err != nil {
		return Config{}, err
	}

	deliveryURLValue, err := stringValue(lookup, "DELIVERY_BASE_URL", "http://localhost:8080")
	if err != nil {
		return Config{}, err
	}
	deliveryURL, err := url.Parse(deliveryURLValue)
	if err != nil || !deliveryURL.IsAbs() || deliveryURL.Hostname() == "" || (deliveryURL.Scheme != "http" && deliveryURL.Scheme != "https") {
		return Config{}, fmt.Errorf("DELIVERY_BASE_URL must be an absolute HTTP or HTTPS URL with a host")
	}

	connectTimeout, err := durationValue(lookup, "DELIVERY_CONNECT_TIMEOUT", 2*time.Second)
	if err != nil {
		return Config{}, err
	}
	responseTimeout, err := durationValue(lookup, "DELIVERY_RESPONSE_TIMEOUT", 5*time.Second)
	if err != nil {
		return Config{}, err
	}
	retryMaxAttempts, err := integerValue(lookup, "DELIVERY_RETRY_MAX_ATTEMPTS", 5)
	if err != nil {
		return Config{}, err
	}
	if retryMaxAttempts < 1 {
		return Config{}, fmt.Errorf("DELIVERY_RETRY_MAX_ATTEMPTS must be at least 1")
	}
	retryInitialBackoff, err := durationValue(lookup, "DELIVERY_RETRY_INITIAL_BACKOFF", time.Second)
	if err != nil {
		return Config{}, err
	}
	retryMaxBackoff, err := durationValue(lookup, "DELIVERY_RETRY_MAX_BACKOFF", 30*time.Second)
	if err != nil {
		return Config{}, err
	}
	if retryInitialBackoff > retryMaxBackoff {
		return Config{}, fmt.Errorf("DELIVERY_RETRY_INITIAL_BACKOFF must not exceed DELIVERY_RETRY_MAX_BACKOFF")
	}

	return Config{
		ListenAddress:       listenAddress,
		DeliveryURL:         deliveryURL,
		ConnectTimeout:      connectTimeout,
		ResponseTimeout:     responseTimeout,
		RetryMaxAttempts:    retryMaxAttempts,
		RetryInitialBackoff: retryInitialBackoff,
		RetryMaxBackoff:     retryMaxBackoff,
	}, nil
}

func stringValue(lookup func(string) (string, bool), name, defaultValue string) (string, error) {
	value, ok := lookup(name)
	if !ok {
		return defaultValue, nil
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return "", fmt.Errorf("%s must not be empty", name)
	}
	return value, nil
}

func durationValue(lookup func(string) (string, bool), name string, defaultValue time.Duration) (time.Duration, error) {
	value, err := stringValue(lookup, name, defaultValue.String())
	if err != nil {
		return 0, err
	}
	duration, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("%s must be a valid duration: %w", name, err)
	}
	if duration <= 0 {
		return 0, fmt.Errorf("%s must be greater than zero", name)
	}
	return duration, nil
}

func integerValue(lookup func(string) (string, bool), name string, defaultValue int) (int, error) {
	value, err := stringValue(lookup, name, strconv.Itoa(defaultValue))
	if err != nil {
		return 0, err
	}
	integer, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer: %w", name, err)
	}
	return integer, nil
}

func validateListenAddress(address string) error {
	_, portValue, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("COURIER_LISTEN_ADDRESS must be a host:port address: %w", err)
	}
	port, err := strconv.Atoi(portValue)
	if err != nil || port < 1 || port > 65535 {
		return fmt.Errorf("COURIER_LISTEN_ADDRESS must use a port between 1 and 65535")
	}
	return nil
}
