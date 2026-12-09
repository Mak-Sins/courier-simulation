package delivery

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/Mak-Sins/courier-simulation/internal/metrics"
)

type RetryPolicy struct {
	MaxAttempts    int
	InitialBackoff time.Duration
	MaxBackoff     time.Duration
}

type RetryingClient struct {
	client *Client
	policy RetryPolicy
}

func NewRetryingClient(client *Client, policy RetryPolicy) (*RetryingClient, error) {
	if client == nil {
		return nil, errors.New("Delivery client is required")
	}
	if policy.MaxAttempts < 1 {
		return nil, errors.New("Delivery retry max attempts must be at least one")
	}
	if policy.InitialBackoff <= 0 {
		return nil, errors.New("Delivery retry initial backoff must be greater than zero")
	}
	if policy.MaxBackoff <= 0 {
		return nil, errors.New("Delivery retry max backoff must be greater than zero")
	}
	if policy.InitialBackoff > policy.MaxBackoff {
		return nil, errors.New("Delivery retry initial backoff must not exceed max backoff")
	}
	return &RetryingClient{client: client, policy: policy}, nil
}

func (c *RetryingClient) GetSnapshot(ctx context.Context) (Snapshot, error) {
	var snapshot Snapshot
	err := c.retry(ctx, "snapshot", func() error {
		result, err := c.client.GetSnapshot(ctx)
		if err == nil {
			snapshot = result
		}
		return err
	})
	return snapshot, err
}

func (c *RetryingClient) ApplyTransition(
	ctx context.Context,
	driverID string,
	request TransitionRequest,
) (CommandResponse, error) {
	request = cloneTransitionRequest(request)
	var response CommandResponse
	err := c.retry(ctx, "transition", func() error {
		result, err := c.client.ApplyTransition(ctx, driverID, request)
		if err == nil {
			response = result
		}
		return err
	})
	return response, err
}

func (c *RetryingClient) ScheduleDeadline(
	ctx context.Context,
	driverID string,
	request DeadlineRequest,
) (CommandResponse, error) {
	var response CommandResponse
	err := c.retry(ctx, "deadline", func() error {
		result, err := c.client.ScheduleDeadline(ctx, driverID, request)
		if err == nil {
			response = result
		}
		return err
	})
	return response, err
}

func (c *RetryingClient) CompleteAssignment(
	ctx context.Context,
	assignmentID string,
	request CompletionRequest,
) (CommandResponse, error) {
	var response CommandResponse
	err := c.retry(ctx, "completion", func() error {
		result, err := c.client.CompleteAssignment(ctx, assignmentID, request)
		if err == nil {
			response = result
		}
		return err
	})
	return response, err
}

func (c *RetryingClient) retry(ctx context.Context, operationName string, operation func() error) error {
	backoff := c.policy.InitialBackoff
	for attempt := 1; attempt <= c.policy.MaxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := operation()
		if err == nil {
			return nil
		}
		if attempt == c.policy.MaxAttempts || !retryable(err) {
			return err
		}
		metrics.ObserveRetry(operationName)
		if err := wait(ctx, backoff); err != nil {
			return fmt.Errorf("wait before retrying Delivery request: %w", err)
		}
		backoff = nextBackoff(backoff, c.policy.MaxBackoff)
	}
	return errors.New("Delivery retry attempts exhausted")
}

func retryable(err error) bool {
	var transportError *TransportError
	if errors.As(err, &transportError) {
		return true
	}
	var httpError *HTTPError
	return errors.As(err, &httpError) &&
		httpError.StatusCode >= http.StatusInternalServerError &&
		httpError.StatusCode <= 599
}

func wait(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func nextBackoff(current, maximum time.Duration) time.Duration {
	if current >= maximum || current > maximum/2 {
		return maximum
	}
	return current * 2
}

func cloneTransitionRequest(request TransitionRequest) TransitionRequest {
	if request.NextTransitionAt != nil {
		nextTransitionAt := *request.NextTransitionAt
		request.NextTransitionAt = &nextTransitionAt
	}
	return request
}
