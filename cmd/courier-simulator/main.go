package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"sort"
	"syscall"
	"time"

	"github.com/Mak-Sins/courier-simulation/internal/config"
	"github.com/Mak-Sins/courier-simulation/internal/delivery"
	"github.com/Mak-Sins/courier-simulation/internal/httpserver"
	"github.com/Mak-Sins/courier-simulation/internal/recovery"
	"github.com/Mak-Sins/courier-simulation/internal/simulation"
)

func main() {
	if err := run(); err != nil {
		slog.Error("courier simulator stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	client, err := delivery.NewClient(cfg.DeliveryURL, cfg.ConnectTimeout, cfg.ResponseTimeout)
	if err != nil {
		return err
	}
	deliveryAPI, err := delivery.NewRetryingClient(client, delivery.RetryPolicy{
		MaxAttempts:    cfg.RetryMaxAttempts,
		InitialBackoff: cfg.RetryInitialBackoff,
		MaxBackoff:     cfg.RetryMaxBackoff,
	})
	if err != nil {
		return err
	}

	server := httpserver.New(cfg.ListenAddress)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	serverErrors := make(chan error, 1)
	go func() {
		serverErrors <- server.ListenAndServe()
	}()

	type initialStateResult struct {
		state recovery.State
		err   error
	}
	initialState := make(chan initialStateResult, 1)
	go func() {
		state, err := waitForInitialState(ctx, deliveryAPI, cfg.RetryMaxBackoff)
		initialState <- initialStateResult{state: state, err: err}
	}()

	select {
	case err := <-serverErrors:
		stop()
		if err == nil {
			return errors.New("HTTP server stopped before initialization")
		}
		return err
	case <-ctx.Done():
		return shutdownServer(server)
	case result := <-initialState:
		if result.err != nil {
			stop()
			return errors.Join(result.err, shutdownServer(server))
		}

		runtimes, err := driverRuntimes(result.state)
		if err != nil {
			stop()
			return errors.Join(err, shutdownServer(server))
		}
		manager, err := simulation.NewManager(ctx, runtimes, simulation.ManagerOptions{})
		if err != nil {
			stop()
			return errors.Join(err, shutdownServer(server))
		}
		defer manager.Close()

		completionProcessor, err := simulation.NewCompletionProcessor(manager, deliveryAPI)
		if err != nil {
			stop()
			return errors.Join(err, shutdownServer(server))
		}
		driverActionProcessor, err := simulation.NewDriverActionProcessor(manager, deliveryAPI)
		if err != nil {
			stop()
			return errors.Join(err, shutdownServer(server))
		}
		completionErrors := make(chan error, 1)
		go func() {
			completionErrors <- completionProcessor.Run(ctx)
		}()
		driverActionErrors := make(chan error, 1)
		go func() {
			driverActionErrors <- driverActionProcessor.Run(ctx)
		}()

		server.SetAssignmentService(manager)
		server.SetReady(true)
		select {
		case err := <-serverErrors:
			if err == nil {
				err = errors.New("HTTP server stopped unexpectedly")
			}
			stop()
			server.SetReady(false)
			server.SetAssignmentService(nil)
			if shutdownErr := shutdownServer(server); shutdownErr != nil {
				err = errors.Join(err, shutdownErr)
			}
			return err
		case err := <-completionErrors:
			if err == nil {
				err = errors.New("completion processor stopped unexpectedly")
			}
			stop()
			server.SetReady(false)
			server.SetAssignmentService(nil)
			if shutdownErr := shutdownServer(server); shutdownErr != nil {
				err = errors.Join(err, shutdownErr)
			}
			return fmt.Errorf("completion processor failed: %w", err)
		case err := <-driverActionErrors:
			if err == nil {
				err = errors.New("driver action processor stopped unexpectedly")
			}
			stop()
			server.SetReady(false)
			server.SetAssignmentService(nil)
			if shutdownErr := shutdownServer(server); shutdownErr != nil {
				err = errors.Join(err, shutdownErr)
			}
			return fmt.Errorf("driver action processor failed: %w", err)
		case <-ctx.Done():
			server.SetReady(false)
			server.SetAssignmentService(nil)
			if err := shutdownServer(server); err != nil {
				return err
			}
			return nil
		}
	}
}

func waitForInitialState(
	ctx context.Context,
	api recovery.DeliveryAPI,
	retryDelay time.Duration,
) (recovery.State, error) {
	for {
		state, err := recovery.Reconcile(ctx, api, time.Now())
		if err == nil {
			return state, nil
		}
		if ctx.Err() != nil {
			return recovery.State{}, ctx.Err()
		}
		slog.Error("failed to reconcile with Delivery; retrying", "error", err, "retry_in", retryDelay)
		timer := time.NewTimer(retryDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return recovery.State{}, ctx.Err()
		case <-timer.C:
		}
	}
}

func driverRuntimes(state recovery.State) ([]simulation.DriverRuntime, error) {
	driverIDs := make([]string, 0, len(state.Drivers))
	for driverID := range state.Drivers {
		driverIDs = append(driverIDs, driverID)
	}
	sort.Strings(driverIDs)

	runtimes := make([]simulation.DriverRuntime, 0, len(driverIDs))
	for _, driverID := range driverIDs {
		driver := state.Drivers[driverID]
		runtime := simulation.DriverRuntime{Snapshot: driver.Snapshot}
		if driver.Snapshot.ActiveAssignmentID != nil {
			assignment, exists := state.Assignments[*driver.Snapshot.ActiveAssignmentID]
			if !exists {
				return nil, fmt.Errorf("reconciled driver %q references missing assignment %q",
					driverID, *driver.Snapshot.ActiveAssignmentID)
			}
			activeAssignment := assignment.Snapshot
			runtime.Assignment = &activeAssignment
		}
		runtimes = append(runtimes, runtime)
	}
	return runtimes, nil
}

func shutdownServer(server *httpserver.Server) error {
	shutdownContext, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return server.Shutdown(shutdownContext)
}
