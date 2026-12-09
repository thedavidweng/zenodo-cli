package zenodo

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Client struct {
	BaseURL    string
	Token      string
	HTTPClient *http.Client
	Retries    int
}

func NewClient(baseURL, token string) *Client {
	return &Client{
		BaseURL:    strings.TrimRight(baseURL, "/"),
		Token:      token,
		HTTPClient: &http.Client{Timeout: 30 * time.Second},
		Retries:    3,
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

// ListRecords returns records owned by the authenticated user.
func (c *Client) ListRecords(ctx context.Context) (SearchResponse, error) {
	var resp SearchResponse
	err := c.do(ctx, http.MethodGet, "/api/user/records", nil, &resp)
	return resp, err
}

// SearchRecords searches public records with the given query string.
func (c *Client) SearchRecords(ctx context.Context, query string) (SearchResponse, error) {
	var resp SearchResponse
	err := c.do(ctx, http.MethodGet, "/api/records?q="+url.QueryEscape(query), nil, &resp)
	return resp, err
}

// CreateRecord creates a new draft record with the given metadata.
// meta can be a RecordMetadata struct or a raw map[string]any from JSON.
func (c *Client) CreateRecord(ctx context.Context, meta any) (*Record, error) {
	body := map[string]any{"metadata": meta}
	var rec Record
	if err := c.do(ctx, http.MethodPost, "/api/records", body, &rec); err != nil {
		return nil, err
	}
	return &rec, nil
}

// GetRecord retrieves a published record by ID.
func (c *Client) GetRecord(ctx context.Context, id string) (*Record, error) {
	var rec Record
	if err := c.do(ctx, http.MethodGet, "/api/records/"+id, nil, &rec); err != nil {
		return nil, err
	}
	return &rec, nil
}

// GetDraft retrieves a draft record by ID.
func (c *Client) GetDraft(ctx context.Context, id string) (*Record, error) {
	var rec Record
	if err := c.do(ctx, http.MethodGet, "/api/records/"+id+"/draft", nil, &rec); err != nil {
		return nil, err
	}
	return &rec, nil
}

// DeleteDraft deletes a draft record by ID.
func (c *Client) DeleteDraft(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/api/records/"+id+"/draft", nil, nil)
}

// PublishDraft publishes a draft record.
func (c *Client) PublishDraft(ctx context.Context, id string) (*Record, error) {
	var rec Record
	if err := c.do(ctx, http.MethodPost, "/api/records/"+id+"/draft/actions/publish", nil, &rec); err != nil {
		return nil, err
	}
	return &rec, nil
}

// NewVersion creates a new draft version of an existing record.
func (c *Client) NewVersion(ctx context.Context, id string) (*Record, error) {
	var rec Record
	if err := c.do(ctx, http.MethodPost, "/api/records/"+id+"/versions", nil, &rec); err != nil {
		return nil, err
	}
	return &rec, nil
}

// UploadFile uploads a local file to a draft record via init, content, commit.
func (c *Client) UploadFile(ctx context.Context, id, filePath string) error {
	info, err := os.Stat(filePath)
	if err != nil {
		return fmt.Errorf("read file %s: %w", filePath, err)
	}
	if info.IsDir() {
		return fmt.Errorf("read file %s: is a directory", filePath)
	}

	filename := filepath.Base(filePath)

	initBody := []map[string]any{{"key": filename}}
	if err := c.do(ctx, http.MethodPost, "/api/records/"+id+"/draft/files", initBody, nil); err != nil {
		return fmt.Errorf("init upload: %w", err)
	}

	openFile := func() (io.ReadCloser, error) {
		return os.Open(filePath)
	}
	if err := c.doRequest(ctx, http.MethodPut, "/api/records/"+id+"/draft/files/"+url.PathEscape(filename)+"/content", openFile, "application/octet-stream", info.Size(), nil); err != nil {
		return fmt.Errorf("upload content: %w", err)
	}

	if err := c.do(ctx, http.MethodPost, "/api/records/"+id+"/draft/files/"+url.PathEscape(filename)+"/commit", nil, nil); err != nil {
		return fmt.Errorf("commit file: %w", err)
	}

	return nil
}

// ListFiles lists files in a draft record.
func (c *Client) ListFiles(ctx context.Context, id string) ([]RecordFile, error) {
	var resp struct {
		Entries []RecordFile `json:"entries"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/records/"+id+"/draft/files", nil, &resp); err != nil {
		return nil, err
	}
	return resp.Entries, nil
}

// DeleteFile deletes a file from a draft record.
func (c *Client) DeleteFile(ctx context.Context, id, filename string) error {
	return c.do(ctx, http.MethodDelete, "/api/records/"+id+"/draft/files/"+filename, nil, nil)
}

// ListPublishedFiles lists files on a published record.
func (c *Client) ListPublishedFiles(ctx context.Context, id string) ([]RecordFile, error) {
	var resp struct {
		Entries []RecordFile `json:"entries"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/records/"+id+"/files", nil, &resp); err != nil {
		return nil, err
	}
	return resp.Entries, nil
}

// ListVersions returns all versions of a record.
func (c *Client) ListVersions(ctx context.Context, id string) (SearchResponse, error) {
	var resp SearchResponse
	err := c.do(ctx, http.MethodGet, "/api/records/"+id+"/versions", nil, &resp)
	return resp, err
}

// ReserveDOI reserves a DOI for a draft record.
func (c *Client) ReserveDOI(ctx context.Context, id string) (*Record, error) {
	var rec Record
	if err := c.do(ctx, http.MethodPost, "/api/records/"+id+"/draft/pids/doi", nil, &rec); err != nil {
		return nil, err
	}
	return &rec, nil
}

// SubmitToCommunity submits a draft record for community review.
func (c *Client) SubmitToCommunity(ctx context.Context, id, communityID string) error {
	body := map[string]any{
		"receiver": map[string]any{
			"community": communityID,
		},
	}
	return c.do(ctx, http.MethodPut, "/api/records/"+id+"/draft/review", body, nil)
}

// GetFile retrieves metadata for a single file in a draft record.
func (c *Client) GetFile(ctx context.Context, id, filename string) (*RecordFile, error) {
	var f RecordFile
	if err := c.do(ctx, http.MethodGet, "/api/records/"+id+"/draft/files/"+filename, nil, &f); err != nil {
		return nil, err
	}
	return &f, nil
}

// ImportFiles imports files from the previous version into a new draft.
func (c *Client) ImportFiles(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, "/api/records/"+id+"/draft/actions/files-import", nil, nil)
}

// ListRequests lists review/community-submission requests.
func (c *Client) ListRequests(ctx context.Context, query string) (SearchResponse, error) {
	var resp SearchResponse
	path := "/api/requests"
	if query != "" {
		path += "?q=" + url.QueryEscape(query)
	}
	err := c.do(ctx, http.MethodGet, path, nil, &resp)
	return resp, err
}

// ResolveLatest returns the ID of the latest version of a record.
// If the record has no newer version, the original ID is returned.
func (c *Client) ResolveLatest(ctx context.Context, id string) (string, error) {
	var latestRec Record
	if err := c.do(ctx, http.MethodGet, "/api/records/"+id+"/versions/latest", nil, &latestRec); err != nil {
		return "", fmt.Errorf("resolve latest: %w", err)
	}
	return latestRec.ID, nil
}

// DownloadRecord downloads all files from a published record into destdir.
func (c *Client) DownloadRecord(ctx context.Context, id, destdir string) error {
	rec, err := c.GetRecord(ctx, id)
	if err != nil {
		return fmt.Errorf("get record: %w", err)
	}

	if err := os.MkdirAll(destdir, 0o755); err != nil {
		return fmt.Errorf("create dir: %w", err)
	}

	for _, f := range rec.Files {
		if err := c.downloadFile(ctx, id, destdir, f.Key); err != nil {
			return err
		}
	}

	return nil
}

func (c *Client) downloadFile(ctx context.Context, id, destdir, key string) error {
	downloadURL := fmt.Sprintf("%s/api/records/%s/files/%s/content", c.BaseURL, id, url.PathEscape(key))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, http.NoBody)
	if err != nil {
		return fmt.Errorf("create request for %s: %w", key, err)
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	// Zenodo's content endpoint returns 406 for "application/octet-stream";
	// content negotiation only accepts the browser-style default.
	req.Header.Set("Accept", "*/*")

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("download %s: %w", key, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 400 {
		return fmt.Errorf("download %s: HTTP %d", key, resp.StatusCode)
	}

	destPath := filepath.Join(destdir, key)
	out, err := os.Create(destPath)
	if err != nil {
		return fmt.Errorf("create file %s: %w", destPath, err)
	}

	_, copyErr := io.Copy(out, resp.Body)
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(destPath)
		return fmt.Errorf("write file %s: %w", destPath, copyErr)
	}
	if closeErr != nil {
		_ = os.Remove(destPath)
		return fmt.Errorf("close file %s: %w", destPath, closeErr)
	}
	return nil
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
	req.Header.Set("Authorization", "Bearer "+c.Token)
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
	}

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
		msg = apiErr.Message
		for _, e := range apiErr.Errors {
			msg += fmt.Sprintf("; %s: %s", e.Field, strings.Join(e.Messages, ", "))
		}
	}
	if msg == "" {
		msg = string(bodyBytes)
	}
	return &APIError{StatusCode: statusCode, Message: msg}
}
