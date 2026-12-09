package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Mak-Sins/courier-simulation/internal/delivery"
	"github.com/Mak-Sins/courier-simulation/internal/metrics"
	"github.com/Mak-Sins/courier-simulation/internal/simulation"
)

const maxAssignmentBodyBytes = 1 << 20

type AssignmentService interface {
	Assign(context.Context, delivery.AssignmentRequest) (simulation.AssignmentDisposition, error)
}

type Server struct {
	httpServer        *http.Server
	ready             atomic.Bool
	assignmentMu      sync.RWMutex
	assignmentService AssignmentService
}

func New(address string) *Server {
	s := &Server{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("alive\n"))
	})
	mux.HandleFunc("GET /health/ready", func(w http.ResponseWriter, _ *http.Request) {
		if !s.ready.Load() {
			http.Error(w, "not ready", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ready\n"))
	})
	mux.HandleFunc("POST /internal/v1/assignments", s.handleAssignment)
	mux.Handle("/metrics", metrics.Handler())

	s.httpServer = &http.Server{
		Addr:              address,
		Handler:           metricsMiddleware(mux),
		ReadHeaderTimeout: 5 * time.Second,
	}
	return s
}

func (s *Server) Handler() http.Handler {
	return s.httpServer.Handler
}

// SetReady reports whether Delivery snapshot reconciliation has completed successfully.
func (s *Server) SetReady(ready bool) {
	s.ready.Store(ready)
	metrics.SetReady(ready)
}

func (s *Server) SetAssignmentService(service AssignmentService) {
	s.assignmentMu.Lock()
	s.assignmentService = service
	s.assignmentMu.Unlock()
}

func (s *Server) handleAssignment(w http.ResponseWriter, r *http.Request) {
	request, err := decodeAssignment(w, r)
	if err != nil {
		status := http.StatusBadRequest
		var maxBytesError *http.MaxBytesError
		if errors.As(err, &maxBytesError) {
			status = http.StatusRequestEntityTooLarge
		}
		http.Error(w, err.Error(), status)
		return
	}
	if request.AssignmentID == "" || request.OrderID == "" || request.DriverID == "" ||
		request.CompletionDueAt.IsZero() {
		http.Error(w, "assignmentId, orderId, driverId, and completionDueAt are required", http.StatusBadRequest)
		return
	}

	s.assignmentMu.RLock()
	service := s.assignmentService
	s.assignmentMu.RUnlock()
	if service == nil {
		http.Error(w, "assignment service is not ready", http.StatusServiceUnavailable)
		return
	}

	if _, err := service.Assign(r.Context(), request); err != nil {
		switch {
		case errors.Is(err, simulation.ErrAssignmentConflict),
			errors.Is(err, simulation.ErrDriverHasActiveAssignment):
			http.Error(w, err.Error(), http.StatusConflict)
		case errors.Is(err, simulation.ErrDriverNotFound):
			http.Error(w, err.Error(), http.StatusNotFound)
		case errors.Is(err, simulation.ErrManagerStopped):
			http.Error(w, "assignment service is not available", http.StatusServiceUnavailable)
		default:
			slog.Error("failed to schedule courier assignment", "assignment_id", request.AssignmentID, "error", err)
			http.Error(w, "failed to schedule assignment", http.StatusInternalServerError)
		}
		return
	}

	w.WriteHeader(http.StatusAccepted)
}

func decodeAssignment(w http.ResponseWriter, r *http.Request) (delivery.AssignmentRequest, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxAssignmentBodyBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()

	var request delivery.AssignmentRequest
	if err := decoder.Decode(&request); err != nil {
		return delivery.AssignmentRequest{}, fmt.Errorf("decode assignment request: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return delivery.AssignmentRequest{}, errors.New("assignment request must contain one JSON value")
		}
		return delivery.AssignmentRequest{}, fmt.Errorf("decode trailing assignment request data: %w", err)
	}
	return request, nil
}

func (s *Server) ListenAndServe() error {
	err := s.httpServer.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func (s *Server) Shutdown(ctx context.Context) error {
	return s.httpServer.Shutdown(ctx)
}

type metricsResponseWriter struct {
	http.ResponseWriter
	status int
}

func (w *metricsResponseWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *metricsResponseWriter) Write(body []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(body)
}

func metricsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		recorder := &metricsResponseWriter{ResponseWriter: w}
		next.ServeHTTP(recorder, r)
		status := recorder.status
		if status == 0 {
			status = http.StatusOK
		}
		metrics.ObserveHTTP(r.Method, status, time.Since(start).Seconds())
	})
}
