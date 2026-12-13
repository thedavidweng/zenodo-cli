package zenodo

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type Client struct {
	BaseURL    string
	Token      string
	HTTPClient *http.Client
	Retries    int

	authHeader string
}

func NewClient(baseURL, token string) *Client {
	transport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		transport = &http.Transport{}
	}
	transport = transport.Clone()
	transport.MaxIdleConns = 64
	transport.MaxIdleConnsPerHost = 16
	return &Client{
		BaseURL:    strings.TrimRight(baseURL, "/"),
		Token:      token,
		HTTPClient: &http.Client{Timeout: 30 * time.Second, Transport: transport},
		Retries:    3,
		authHeader: "Bearer " + token,
	}
}

func EnsureLeadingSlash(path string) string {
	if path == "" || path[0] != '/' {
		return "/" + path
	}
	return path
}

// APIError carries the HTTP status code so callers can distinguish 4xx from 5xx.
type APIError struct {
	StatusCode int
	Message    string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("API error (HTTP %d): %s", e.StatusCode, e.Message)
}

// Do is the public wrapper used by the api command.
func (c *Client) Do(ctx context.Context, method, path string, body, result any) error {
	return c.doMedia(ctx, method, EnsureLeadingSlash(path), "", "", body, result)
}

// DoWithMedia is Do with Accept/Content-Type overrides (empty keeps application/json),
// e.g. application/vnd.inveniordm.v1+json for the InvenioRDM schema.
func (c *Client) DoWithMedia(ctx context.Context, method, path, accept, contentType string, body, result any) error {
	return c.doMedia(ctx, method, EnsureLeadingSlash(path), accept, contentType, body, result)
}

func (c *Client) do(ctx context.Context, method, path string, body, result any) error {
	return c.doMedia(ctx, method, path, "", "", body, result)
}

func (c *Client) doMedia(ctx context.Context, method, path, accept, contentType string, body, result any) error {
	if contentType == "" {
		contentType = "application/json"
	}
	if body == nil {
		return c.doRequestAccept(ctx, method, path, nil, contentType, accept, -1, result)
	}
	bodyBytes, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("marshal body: %w", err)
	}
	openBody := func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(bodyBytes)), nil
	}
	return c.doRequestAccept(ctx, method, path, openBody, contentType, accept, int64(len(bodyBytes)), result)
}

// doRequest calls openBody, when non-nil, once per attempt so a body reader closed
// by the transport after a failed attempt can be reopened. Retry policy:
// docs/adr/0001-retry-strategy.md. A contentLength below zero streams the body
// with chunked transfer encoding; Zenodo rejects chunked bodies on several
// endpoints (e.g. file upload init fails with "_schema: No files to upload"),
// so callers pass the real length whenever it is known.
func (c *Client) doRequest(ctx context.Context, method, path string, openBody func() (io.ReadCloser, error), contentType string, contentLength int64, result any) error {
	return c.doRequestAccept(ctx, method, path, openBody, contentType, "", contentLength, result)
}

func (c *Client) doRequestAccept(ctx context.Context, method, path string, openBody func() (io.ReadCloser, error), contentType, accept string, contentLength int64, result any) error {
	var lastErr error
	for attempt := 0; attempt <= c.Retries; attempt++ {
		if attempt > 0 {
			backoff := time.Duration(1<<uint(attempt-1)) * 100 * time.Millisecond
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(backoff):
			}
		}

		var reqBody io.ReadCloser
		if openBody != nil {
			var err error
			reqBody, err = openBody()
			if err != nil {
				return fmt.Errorf("open body: %w", err)
			}
		}

		req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, reqBody)
		if err != nil {
			if reqBody != nil {
				_ = reqBody.Close()
			}
			return fmt.Errorf("create request: %w", err)
		}
		c.setAuthHeaders(req, contentType)
		if accept != "" {
			req.Header.Set("Accept", accept)
		}
		if reqBody != nil {
			req.ContentLength = contentLength
		}

		resp, err := c.HTTPClient.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("request failed: %w", err)
			continue
		}

		retryAfter := parseRetryAfter(resp)
		err = c.handleResponse(resp, result)
		if err == nil {
			return nil
		}
		if resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != 429 {
			return err
		}
		lastErr = err

		if resp.StatusCode == 429 && retryAfter > 0 && attempt < c.Retries {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(retryAfter):
			}
		}
	}

	return lastErr
}

func parseRetryAfter(resp *http.Response) time.Duration {
	secs, err := strconv.Atoi(resp.Header.Get("Retry-After"))
	if err != nil {
		return 0
	}
	if wait := time.Duration(secs) * time.Second; wait < 60*time.Second {
		return wait
	}
	return 60 * time.Second
}

func (c *Client) setAuthHeaders(req *http.Request, contentType string) {
	auth := c.authHeader
	if auth == "" {
		auth = "Bearer " + c.Token
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
}

func (c *Client) handleResponse(resp *http.Response, result any) error {
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 400 {
		bodyBytes, err := io.ReadAll(resp.Body)
		if err != nil {
			return fmt.Errorf("read error response: %w", err)
		}
		return parseAPIError(resp.StatusCode, bodyBytes)
	}

	if resp.StatusCode == http.StatusNoContent {
		return nil
	}

	if result != nil {
		if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
		return nil
	}

	// Drain a bounded prefix of the unread body so the transport can reuse
	// the HTTP/1.1 keep-alive connection instead of closing it.
	_, _ = io.CopyN(io.Discard, resp.Body, 4096)
	return nil
}

func parseAPIError(statusCode int, bodyBytes []byte) error {
	var apiErr struct {
		Message string `json:"message"`
		Errors  []struct {
			Field    string   `json:"field"`
			Messages []string `json:"messages"`
		} `json:"errors"`
	}
	msg := ""
	if json.Unmarshal(bodyBytes, &apiErr) == nil {
		var sb strings.Builder
		sb.WriteString(apiErr.Message)
		for _, e := range apiErr.Errors {
			sb.WriteString("; ")
			sb.WriteString(e.Field)
			sb.WriteString(": ")
			sb.WriteString(strings.Join(e.Messages, ", "))
		}
		msg = sb.String()
	}
	if msg == "" {
		msg = string(bodyBytes)
	}
	return &APIError{StatusCode: statusCode, Message: msg}
}
