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
	"sync"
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

// requestOptions is the single bag of inputs the request executor needs;
// every exported and internal entry point funnels into execute with one.
type requestOptions struct {
	method        string
	path          string
	accept        string
	contentType   string
	openBody      func() (io.ReadCloser, error)
	contentLength int64
	result        any
}

// Do is the public wrapper used by the api command.
func (c *Client) Do(ctx context.Context, method, path string, body, result any) error {
	return c.doJSON(ctx, method, EnsureLeadingSlash(path), "", "", body, result)
}

// DoWithMedia is Do with Accept/Content-Type overrides (empty keeps application/json),
// e.g. application/vnd.inveniordm.v1+json for the InvenioRDM schema.
func (c *Client) DoWithMedia(ctx context.Context, method, path, accept, contentType string, body, result any) error {
	return c.doJSON(ctx, method, EnsureLeadingSlash(path), accept, contentType, body, result)
}

func (c *Client) do(ctx context.Context, method, path string, body, result any) error {
	return c.doJSON(ctx, method, path, "", "", body, result)
}

func (c *Client) doJSON(ctx context.Context, method, path, accept, contentType string, body, result any) error {
	opts := requestOptions{
		method:        method,
		path:          path,
		accept:        accept,
		contentType:   contentType,
		contentLength: -1,
		result:        result,
	}
	if opts.contentType == "" {
		opts.contentType = "application/json"
	}
	if body != nil {
		var bodyBytes []byte
		switch raw := body.(type) {
		case json.RawMessage:
			bodyBytes = raw
		case []byte:
			bodyBytes = raw
		default:
			var err error
			bodyBytes, err = json.Marshal(body)
			if err != nil {
				return fmt.Errorf("marshal body: %w", err)
			}
		}
		opts.openBody = func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(bodyBytes)), nil
		}
		opts.contentLength = int64(len(bodyBytes))
	}
	return c.execute(ctx, &opts)
}

// doRequest calls openBody, when non-nil, once per attempt so a body reader closed
// by the transport after a failed attempt can be reopened. Retry policy:
// docs/adr/0001-retry-strategy.md. A contentLength below zero streams the body
// with chunked transfer encoding; Zenodo rejects chunked bodies on several
// endpoints (e.g. file upload init fails with "_schema: No files to upload"),
// so callers pass the real length whenever it is known.
func (c *Client) doRequest(ctx context.Context, method, path string, openBody func() (io.ReadCloser, error), contentType string, contentLength int64, result any) error {
	return c.execute(ctx, &requestOptions{
		method:        method,
		path:          path,
		contentType:   contentType,
		openBody:      openBody,
		contentLength: contentLength,
		result:        result,
	})
}

// execute is the one deep retrying executor every request goes through.
// It backs off exponentially between attempts, honors Retry-After on 429
// (capped at 60s), retries transport errors and 5xx, and never retries
// other 4xx responses.
func (c *Client) execute(ctx context.Context, opts *requestOptions) error {
	var lastErr error
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()

	wait := func(d time.Duration) error {
		if timer == nil {
			timer = time.NewTimer(d)
		} else {
			timer.Reset(d)
		}
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	}

	for attempt := 0; attempt <= c.Retries; attempt++ {
		if attempt > 0 {
			backoff := time.Duration(1<<uint(attempt-1)) * 100 * time.Millisecond
			if err := wait(backoff); err != nil {
				return err
			}
		}

		var reqBody io.ReadCloser
		if opts.openBody != nil {
			var err error
			reqBody, err = opts.openBody()
			if err != nil {
				return fmt.Errorf("open body: %w", err)
			}
		}

		req, err := http.NewRequestWithContext(ctx, opts.method, c.BaseURL+opts.path, reqBody)
		if err != nil {
			if reqBody != nil {
				_ = reqBody.Close()
			}
			return fmt.Errorf("create request: %w", err)
		}
		c.setAuthHeaders(req, opts.contentType)
		if opts.accept != "" {
			req.Header.Set("Accept", opts.accept)
		}
		if reqBody != nil {
			req.ContentLength = opts.contentLength
		}

		resp, err := c.HTTPClient.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("request failed: %w", err)
			continue
		}

		retryAfter := parseRetryAfter(resp)
		err = c.handleResponse(resp, opts.result)
		if err == nil {
			return nil
		}
		if resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != 429 {
			return err
		}
		lastErr = err

		if resp.StatusCode == 429 && retryAfter > 0 && attempt < c.Retries {
			if err := wait(retryAfter); err != nil {
				return err
			}
		}
	}

	return lastErr
}

// parseRetryAfter reads a Retry-After header as integer seconds or an
// HTTP-date, capped at 60 seconds.
func parseRetryAfter(resp *http.Response) time.Duration {
	header := resp.Header.Get("Retry-After")
	if header == "" {
		return 0
	}
	var wait time.Duration
	if secs, err := strconv.Atoi(header); err == nil {
		wait = time.Duration(secs) * time.Second
	} else if when, err := http.ParseTime(header); err == nil {
		wait = time.Until(when)
	}
	if wait <= 0 {
		return 0
	}
	if wait > 60*time.Second {
		return 60 * time.Second
	}
	return wait
}

func (c *Client) bearerHeader() string {
	if c.authHeader != "" {
		return c.authHeader
	}
	return "Bearer " + c.Token
}

func (c *Client) setAuthHeaders(req *http.Request, contentType string) {
	req.Header.Set("Authorization", c.bearerHeader())
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
}

// maxBodyBufRetain caps both the ContentLength pre-allocation hint and the
// size of a buffer returned to the pool, so a single huge or maliciously
// headed response cannot pin memory in the pool or force a giant upfront
// allocation.
const maxBodyBufRetain = 1 << 20

var bodyBufPool = sync.Pool{New: func() any { return &bytes.Buffer{} }}

func getBodyBuf(contentLength int64) *bytes.Buffer {
	bufp, ok := bodyBufPool.Get().(*bytes.Buffer)
	if !ok {
		bufp = &bytes.Buffer{}
	}
	bufp.Reset()
	if contentLength > 0 {
		grow := maxBodyBufRetain
		if contentLength < int64(maxBodyBufRetain) {
			grow = int(contentLength)
		}
		bufp.Grow(grow)
	}
	return bufp
}

func putBodyBuf(bufp *bytes.Buffer) {
	if bufp.Cap() <= maxBodyBufRetain {
		bodyBufPool.Put(bufp)
	}
}

func (c *Client) handleResponse(resp *http.Response, result any) error {
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 400 {
		bufp := getBodyBuf(min(resp.ContentLength, 64<<10))
		if _, err := bufp.ReadFrom(io.LimitReader(resp.Body, 64<<10)); err != nil {
			putBodyBuf(bufp)
			return fmt.Errorf("read error response: %w", err)
		}
		err := parseAPIError(resp.StatusCode, bufp.Bytes())
		putBodyBuf(bufp)
		return err
	}

	if resp.StatusCode == http.StatusNoContent {
		return nil
	}

	if result != nil {
		bufp := getBodyBuf(resp.ContentLength)
		if _, err := bufp.ReadFrom(resp.Body); err != nil {
			putBodyBuf(bufp)
			return fmt.Errorf("read response: %w", err)
		}
		data := bufp.Bytes()
		if raw, ok := result.(*json.RawMessage); ok {
			if !json.Valid(data) {
				err := json.Unmarshal(data, raw)
				putBodyBuf(bufp)
				if err != nil {
					return fmt.Errorf("decode response: %w", err)
				}
				return fmt.Errorf("decode response: invalid JSON")
			}
			trimmed := bytes.TrimSpace(data)
			*raw = append((*raw)[:0], trimmed...)
			putBodyBuf(bufp)
			return nil
		}
		err := json.Unmarshal(data, result)
		putBodyBuf(bufp)
		if err != nil {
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
