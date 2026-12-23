package metrics

import (
	"net/http"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

var activeAssignmentTimerCount atomic.Int64
var activeDriverTimerCount atomic.Int64

var (
	readiness = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "courier_simulator_ready",
		Help: "Whether the simulator has reconciled successfully with Delivery.",
	})
	lastProgressTimestamp = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "courier_simulator_last_progress_timestamp_seconds",
		Help: "Unix timestamp of the latest successful driver transition or assignment completion in this process.",
	})
	activeDrivers = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "courier_simulator_active_driver_goroutines",
		Help: "Number of active per-driver worker goroutines.",
	})
	transitions = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "courier_simulator_transitions_total",
		Help: "Courier state transitions submitted or reconciled.",
	}, []string{"target"})
	activeAssignmentTimers = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "courier_simulator_active_assignment_timers",
		Help: "Number of active assignment timers.",
	})
	activeDriverTimers = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "courier_simulator_active_driver_timers",
		Help: "Number of active red/green driver timers.",
	})
	httpRequests = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "courier_simulator_http_requests_total",
		Help: "Inbound simulator HTTP requests.",
	}, []string{"method", "status"})
	httpDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "courier_simulator_http_request_duration_seconds",
		Help:    "Inbound simulator HTTP request duration.",
		Buckets: prometheus.DefBuckets,
	}, []string{"method", "status"})
	retries = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "courier_simulator_delivery_retries_total",
		Help: "Delivery client retries.",
	}, []string{"operation"})
	callbackDurations = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "courier_simulator_delivery_callback_duration_seconds",
		Help:    "Delivery callback duration.",
		Buckets: prometheus.DefBuckets,
	}, []string{"operation", "outcome"})
)

func init() {
	prometheus.MustRegister(
		readiness,
		lastProgressTimestamp,
		activeDrivers,
		transitions,
		activeAssignmentTimers,
		activeDriverTimers,
		httpRequests,
		httpDuration,
		retries,
		callbackDurations,
	)
	lastProgressTimestamp.Set(0)
	for _, target := range []string{"RED", "GREEN"} {
		transitions.WithLabelValues(target).Add(0)
	}
	for _, operation := range []string{"snapshot", "transition", "deadline", "completion"} {
		retries.WithLabelValues(operation).Add(0)
		callbackDurations.WithLabelValues(operation, "success").Observe(0)
	}
}

func Handler() http.Handler {
	return promhttp.Handler()
}

func SetReady(ready bool) {
	if ready {
		readiness.Set(1)
	} else {
		readiness.Set(0)
	}
}

func ObserveProgress() {
	lastProgressTimestamp.Set(float64(time.Now().UnixNano()) / 1_000_000_000)
}

func SetActiveDrivers(count int) {
	activeDrivers.Set(float64(count))
}

func ObserveTransition(target string) {
	transitions.WithLabelValues(target).Inc()
}

func SetActiveAssignmentTimers(count int) {
	activeAssignmentTimers.Set(float64(count))
	activeAssignmentTimerCount.Store(int64(count))
}

func AddActiveAssignmentTimers(delta int) {
	activeAssignmentTimers.Set(float64(activeAssignmentTimerCount.Add(int64(delta))))
}

func SetActiveDriverTimers(count int) {
	activeDriverTimers.Set(float64(count))
	activeDriverTimerCount.Store(int64(count))
}

func AddActiveDriverTimers(delta int) {
	activeDriverTimers.Set(float64(activeDriverTimerCount.Add(int64(delta))))
}

func ObserveHTTP(method string, status int, durationSeconds float64) {
	statusClass := httpStatusClass(status)
	httpRequests.WithLabelValues(method, statusClass).Inc()
	httpDuration.WithLabelValues(method, statusClass).Observe(durationSeconds)
}

func ObserveRetry(operation string) {
	retries.WithLabelValues(operation).Inc()
}

func ObserveCallback(operation, outcome string, durationSeconds float64) {
	callbackDurations.WithLabelValues(operation, outcome).Observe(durationSeconds)
}

func httpStatusClass(status int) string {
	switch {
	case status >= 200 && status < 300:
		return "2xx"
	case status >= 400 && status < 500:
		return "4xx"
	case status >= 500:
		return "5xx"
	default:
		return "other"
	}
}
