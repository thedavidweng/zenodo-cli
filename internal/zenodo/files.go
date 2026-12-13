package zenodo

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const downloadConcurrency = 6

var copyBufPool = sync.Pool{New: func() any {
	buf := make([]byte, 64*1024)
	return &buf
}}

// listFiles decodes the shared `entries` envelope of the file list endpoints.
func (c *Client) listFiles(ctx context.Context, path string) ([]RecordFile, error) {
	var resp struct {
		Entries []RecordFile `json:"entries"`
	}
	if err := c.do(ctx, http.MethodGet, path, nil, &resp); err != nil {
		return nil, err
	}
	return resp.Entries, nil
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
	return c.listFiles(ctx, "/api/records/"+id+"/draft/files")
}

// DeleteFile deletes a file from a draft record.
func (c *Client) DeleteFile(ctx context.Context, id, filename string) error {
	return c.do(ctx, http.MethodDelete, "/api/records/"+id+"/draft/files/"+filename, nil, nil)
}

// ListPublishedFiles lists files on a published record.
func (c *Client) ListPublishedFiles(ctx context.Context, id string) ([]RecordFile, error) {
	return c.listFiles(ctx, "/api/records/"+id+"/files")
}

// GetFile retrieves metadata for a single file in a draft record.
func (c *Client) GetFile(ctx context.Context, id, filename string) (*RecordFile, error) {
	var f RecordFile
	if err := c.do(ctx, http.MethodGet, "/api/records/"+id+"/draft/files/"+filename, nil, &f); err != nil {
		return nil, err
	}
	return &f, nil
}

// DownloadRecord downloads all files from a published record into destdir,
// fetching up to downloadConcurrency files in parallel.
func (c *Client) DownloadRecord(ctx context.Context, id, destdir string) error {
	rec, err := c.GetRecord(ctx, id)
	if err != nil {
		return fmt.Errorf("get record: %w", err)
	}

	if err := os.MkdirAll(destdir, 0o755); err != nil {
		return fmt.Errorf("create dir: %w", err)
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	jobs := make(chan string)
	errCh := make(chan error, 1)

	var wg sync.WaitGroup
	workers := min(downloadConcurrency, max(len(rec.Files), 1))
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for key := range jobs {
				if err := c.downloadFile(ctx, id, destdir, key); err != nil {
					select {
					case errCh <- err:
					default:
					}
					cancel()
					return
				}
			}
		}()
	}

	fed := 0
feed:
	for _, f := range rec.Files {
		select {
		case jobs <- f.Key:
			fed++
		case <-ctx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()

	select {
	case err := <-errCh:
		return err
	default:
	}
	// A caller-side cancellation can stop the feed before every file was
	// even started; never report that partial download as success.
	if fed < len(rec.Files) {
		return fmt.Errorf("download incomplete: %w", ctx.Err())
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

	destPath, err := safeDestPath(destdir, key)
	if err != nil {
		return err
	}
	out, err := os.Create(destPath)
	if err != nil {
		return fmt.Errorf("create file %s: %w", destPath, err)
	}

	bufp, ok := copyBufPool.Get().(*[]byte)
	if !ok {
		fresh := make([]byte, 64*1024)
		bufp = &fresh
	}
	_, copyErr := io.CopyBuffer(out, resp.Body, *bufp)
	copyBufPool.Put(bufp)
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

// safeDestPath joins key onto destdir, creates its parent directories, and
// rejects keys that escape destdir either lexically or through symlinks.
func safeDestPath(destdir, key string) (string, error) {
	destPath := filepath.Join(destdir, key)
	rel, err := filepath.Rel(destdir, destPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("file key %q escapes destination directory", key)
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return "", fmt.Errorf("create dir for %s: %w", destPath, err)
	}
	realDest, err := filepath.EvalSymlinks(destdir)
	if err != nil {
		return "", fmt.Errorf("resolve destination dir: %w", err)
	}
	realParent, err := filepath.EvalSymlinks(filepath.Dir(destPath))
	if err != nil {
		return "", fmt.Errorf("resolve parent dir for %s: %w", destPath, err)
	}
	rel, err = filepath.Rel(realDest, realParent)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("file key %q escapes destination directory through a symlink", key)
	}
	return destPath, nil
}
