package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const maxErrorBodyBytes = 4096

type Client struct {
	baseURL    *url.URL
	httpClient *http.Client
}

type HTTPError struct {
	Method     string
	Path       string
	StatusCode int
	Outcome    string
	Body       string
}

type TransportError struct {
	Method string
	Path   string
	Err    error
}

func (e *TransportError) Error() string {
	return fmt.Sprintf("Delivery request %s %s failed: %v", e.Method, e.Path, e.Err)
}

func (e *TransportError) Unwrap() error {
	return e.Err
}

func (e *HTTPError) Error() string {
	if e.Outcome != "" {
		return fmt.Sprintf("Delivery returned HTTP %d (%s) for %s %s", e.StatusCode, e.Outcome, e.Method, e.Path)
	}
	if e.Body != "" {
		return fmt.Sprintf("Delivery returned HTTP %d for %s %s: %s", e.StatusCode, e.Method, e.Path, e.Body)
	}
	return fmt.Sprintf("Delivery returned HTTP %d for %s %s", e.StatusCode, e.Method, e.Path)
}

func NewClient(baseURL *url.URL, connectTimeout, responseTimeout time.Duration) (*Client, error) {
	if baseURL == nil || !baseURL.IsAbs() || baseURL.Hostname() == "" || (baseURL.Scheme != "http" && baseURL.Scheme != "https") {
		return nil, errors.New("Delivery base URL must be an absolute HTTP or HTTPS URL with a host")
	}
	if baseURL.RawQuery != "" || baseURL.Fragment != "" {
		return nil, errors.New("Delivery base URL must not include a query or fragment")
	}
	if connectTimeout <= 0 {
		return nil, errors.New("Delivery connect timeout must be greater than zero")
	}
	if responseTimeout <= 0 {
		return nil, errors.New("Delivery response timeout must be greater than zero")
	}

	baseURLCopy := *baseURL
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout: connectTimeout,
		}).DialContext,
		TLSHandshakeTimeout: connectTimeout,
	}

	return &Client{
		baseURL: &baseURLCopy,
		httpClient: &http.Client{
			Transport: transport,
			Timeout:   responseTimeout,
		},
	}, nil
}

func (c *Client) GetSnapshot(ctx context.Context) (Snapshot, error) {
	endpoint := c.endpoint("internal", "v1", "courier", "snapshot")
	var snapshot Snapshot
	if err := c.do(ctx, http.MethodGet, endpoint, nil, &snapshot); err != nil {
		return Snapshot{}, err
	}
	return snapshot, nil
}

func (c *Client) ApplyTransition(
	ctx context.Context,
	driverID string,
	request TransitionRequest,
) (CommandResponse, error) {
	endpoint, err := c.identifierEndpoint("internal", "v1", "drivers", driverID, "transitions")
	if err != nil {
		return CommandResponse{}, err
	}
	return c.command(ctx, http.MethodPost, endpoint, request)
}

func (c *Client) ScheduleDeadline(
	ctx context.Context,
	driverID string,
	request DeadlineRequest,
) (CommandResponse, error) {
	endpoint, err := c.identifierEndpoint("internal", "v1", "drivers", driverID, "simulation-deadline")
	if err != nil {
		return CommandResponse{}, err
	}
	return c.command(ctx, http.MethodPut, endpoint, request)
}

func (c *Client) CompleteAssignment(
	ctx context.Context,
	assignmentID string,
	request CompletionRequest,
) (CommandResponse, error) {
	endpoint, err := c.identifierEndpoint("internal", "v1", "assignments", assignmentID, "complete")
	if err != nil {
		return CommandResponse{}, err
	}
	return c.command(ctx, http.MethodPost, endpoint, request)
}

func (c *Client) command(
	ctx context.Context,
	method string,
	endpoint *url.URL,
	request any,
) (CommandResponse, error) {
	var response CommandResponse
	if err := c.do(ctx, method, endpoint, request, &response); err != nil {
		return CommandResponse{}, err
	}
	if response.Outcome == "" {
		return CommandResponse{}, fmt.Errorf("Delivery %s %s response is missing outcome", method, endpoint.EscapedPath())
	}
	return response, nil
}

func (c *Client) do(
	ctx context.Context,
	method string,
	endpoint *url.URL,
	requestBody any,
	responseBody any,
) error {
	var body io.Reader
	if requestBody != nil {
		encoded, err := json.Marshal(requestBody)
		if err != nil {
			return fmt.Errorf("encode Delivery request: %w", err)
		}
		body = bytes.NewReader(encoded)
	}

	request, err := http.NewRequestWithContext(ctx, method, endpoint.String(), body)
	if err != nil {
		return fmt.Errorf("create Delivery request: %w", err)
	}
	if requestBody != nil {
		request.Header.Set("Content-Type", "application/json")
	}

	response, err := c.httpClient.Do(request)
	if err != nil {
		return &TransportError{
			Method: method,
			Path:   endpoint.EscapedPath(),
			Err:    err,
		}
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return newHTTPError(method, endpoint, response)
	}
	if responseBody == nil {
		return nil
	}
	if err := json.NewDecoder(response.Body).Decode(responseBody); err != nil {
		return fmt.Errorf("decode Delivery %s %s response: %w", method, endpoint.EscapedPath(), err)
	}
	return nil
}

func newHTTPError(method string, endpoint *url.URL, response *http.Response) error {
	body, err := io.ReadAll(io.LimitReader(response.Body, maxErrorBodyBytes+1))
	if err != nil {
		return &TransportError{
			Method: method,
			Path:   endpoint.EscapedPath(),
			Err:    fmt.Errorf("read HTTP %d response body: %w", response.StatusCode, err),
		}
	}
	if len(body) > maxErrorBodyBytes {
		body = body[:maxErrorBodyBytes]
	}
	bodyText := strings.TrimSpace(string(body))

	var commandResponse CommandResponse
	if err := json.Unmarshal(body, &commandResponse); err == nil {
		return &HTTPError{
			Method:     method,
			Path:       endpoint.EscapedPath(),
			StatusCode: response.StatusCode,
			Outcome:    commandResponse.Outcome,
			Body:       bodyText,
		}
	}
	return &HTTPError{
		Method:     method,
		Path:       endpoint.EscapedPath(),
		StatusCode: response.StatusCode,
		Body:       bodyText,
	}
}

func (c *Client) endpoint(segments ...string) *url.URL {
	return c.baseURL.JoinPath(segments...)
}

func (c *Client) identifierEndpoint(segments ...string) (*url.URL, error) {
	for _, segment := range segments {
		if segment == "" || segment == "." || segment == ".." || strings.ContainsAny(segment, `/\?#`) {
			return nil, fmt.Errorf("invalid Delivery path segment %q", segment)
		}
	}
	return c.endpoint(segments...), nil
}
