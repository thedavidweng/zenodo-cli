package zenodo

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

const (
	downloadConcurrency  = 6
	copyBufferSize       = 64 * 1024
	largeFileThreshold   = 8 * 1024 * 1024
	transferStreamBudget = 10
)

var errRangeUnsupported = errors.New("range download unsupported")

var copyBufPool = sync.Pool{New: func() any {
	buf := make([]byte, copyBufferSize)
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
	escapedFilename := url.PathEscape(filename)

	initBody := []map[string]any{{"key": filename}}
	if err := c.do(ctx, http.MethodPost, "/api/records/"+id+"/draft/files", initBody, nil); err != nil {
		return fmt.Errorf("init upload: %w", err)
	}

	openFile := func() (io.ReadCloser, error) {
		return os.Open(filePath)
	}
	if err := c.doRequest(ctx, http.MethodPut, "/api/records/"+id+"/draft/files/"+escapedFilename+"/content", openFile, "application/octet-stream", info.Size(), nil); err != nil {
		return fmt.Errorf("upload content: %w", err)
	}

	if err := c.do(ctx, http.MethodPost, "/api/records/"+id+"/draft/files/"+escapedFilename+"/commit", nil, nil); err != nil {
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
	return c.do(ctx, http.MethodDelete, "/api/records/"+id+"/draft/files/"+url.PathEscape(filename), nil, nil)
}

// ListPublishedFiles lists files on a published record.
func (c *Client) ListPublishedFiles(ctx context.Context, id string) ([]RecordFile, error) {
	return c.listFiles(ctx, "/api/records/"+id+"/files")
}

// GetFile retrieves metadata for a single file in a draft record.
func (c *Client) GetFile(ctx context.Context, id, filename string) (*RecordFile, error) {
	var f RecordFile
	if err := c.do(ctx, http.MethodGet, "/api/records/"+id+"/draft/files/"+url.PathEscape(filename), nil, &f); err != nil {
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

	root, err := os.OpenRoot(destdir)
	if err != nil {
		return fmt.Errorf("open destination dir: %w", err)
	}
	defer func() { _ = root.Close() }()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	jobs := make(chan RecordFile)
	errCh := make(chan error, 1)
	transferBudget := make(chan struct{}, transferStreamBudget)

	var wg sync.WaitGroup
	workers := min(downloadConcurrency, max(len(rec.Files), 1))
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for file := range jobs {
				if err := c.downloadFileWithSize(ctx, id, root, file, transferBudget); err != nil {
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
		case jobs <- f:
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

func (c *Client) downloadFileWithSize(ctx context.Context, id string, root *os.Root, file RecordFile, budget chan struct{}) error {
	if file.Size >= largeFileThreshold {
		return c.downloadFileRanged(ctx, id, root, file.Key, file.Size, budget)
	}
	return c.downloadFileSerial(ctx, id, root, file.Key, file.Size, budget)
}

func (c *Client) downloadFileSerial(ctx context.Context, id string, root *os.Root, key string, size int64, budget chan struct{}) error {
	return c.downloadFileSerialMode(ctx, id, root, key, size, budget, false)
}

func (c *Client) downloadFileSerialStaged(ctx context.Context, id string, root *os.Root, key string, size int64, budget chan struct{}) error {
	return c.downloadFileSerialMode(ctx, id, root, key, size, budget, true)
}

func (c *Client) downloadFileSerialMode(ctx context.Context, id string, root *os.Root, key string, size int64, budget chan struct{}, staged bool) error {
	if err := acquireTransferStream(ctx, budget); err != nil {
		return fmt.Errorf("download %s: %w", key, err)
	}
	defer releaseTransferStream(budget)

	req, err := c.newFileContentRequest(ctx, id, key, "")
	if err != nil {
		return err
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("download %s: %w", key, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 400 {
		return fmt.Errorf("download %s: HTTP %d", key, resp.StatusCode)
	}

	if staged {
		out, err := createDownloadOutput(root, key)
		if err != nil {
			return err
		}
		written, copyErr := copySequential(out.file, resp.Body)
		if copyErr != nil {
			out.abort(root)
			return fmt.Errorf("write file %s: %w", key, copyErr)
		}
		if size >= 0 && written != size {
			out.abort(root)
			return fmt.Errorf("write file %s: wrote %d bytes, expected %d", key, written, size)
		}
		return out.commit(root, key)
	}

	out, rel, err := createDirectDownloadOutput(root, key)
	if err != nil {
		return err
	}
	written, copyErr := copySequential(out, resp.Body)
	closeErr := out.Close()
	if copyErr != nil {
		_ = root.Remove(rel)
		return fmt.Errorf("write file %s: %w", key, copyErr)
	}
	if closeErr != nil {
		_ = root.Remove(rel)
		return fmt.Errorf("close file %s: %w", key, closeErr)
	}
	if size >= 0 && written != size {
		_ = root.Remove(rel)
		return fmt.Errorf("write file %s: wrote %d bytes, expected %d", key, written, size)
	}
	return nil
}

func (c *Client) downloadFileRanged(ctx context.Context, id string, root *os.Root, key string, size int64, budget chan struct{}) error {
	parts := splitByteRanges(size, rangeStreamCount(size))
	first := parts[0]
	rangeCtx, cancelRanges := context.WithCancel(ctx)
	defer cancelRanges()

	if err := acquireTransferStream(rangeCtx, budget); err != nil {
		return fmt.Errorf("download %s: %w", key, err)
	}
	req, err := c.newFileContentRequest(rangeCtx, id, key, formatByteRange(first))
	if err != nil {
		releaseTransferStream(budget)
		return err
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		releaseTransferStream(budget)
		return fmt.Errorf("download %s: %w", key, err)
	}

	if resp.StatusCode >= 400 {
		_ = resp.Body.Close()
		releaseTransferStream(budget)
		return fmt.Errorf("download %s: HTTP %d", key, resp.StatusCode)
	}

	if resp.StatusCode == http.StatusOK {
		out, err := createDownloadOutput(root, key)
		if err != nil {
			_ = resp.Body.Close()
			releaseTransferStream(budget)
			return err
		}
		err = writeSerialBody(out.file, resp.Body, size)
		_ = resp.Body.Close()
		releaseTransferStream(budget)
		if err != nil {
			out.abort(root)
			return err
		}
		return out.commit(root, key)
	}

	if resp.StatusCode != http.StatusPartialContent || !contentRangeMatches(resp.Header.Get("Content-Range"), first, size) {
		_ = resp.Body.Close()
		releaseTransferStream(budget)
		return c.downloadFileSerialStaged(ctx, id, root, key, size, budget)
	}

	out, err := createDownloadOutput(root, key)
	if err != nil {
		_ = resp.Body.Close()
		releaseTransferStream(budget)
		return err
	}
	completed := false
	defer func() {
		if !completed {
			out.abort(root)
		}
	}()
	if err := out.file.Truncate(size); err != nil {
		_ = resp.Body.Close()
		releaseTransferStream(budget)
		return fmt.Errorf("allocate file %s: %w", key, err)
	}

	results := make(chan error, len(parts))
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		results <- copyRangeResponse(out.file, resp, first, budget)
	}()
	for _, part := range parts[1:] {
		wg.Add(1)
		go func(part byteRange) {
			defer wg.Done()
			results <- c.downloadRangePart(rangeCtx, id, key, size, out.file, part, budget)
		}(part)
	}

	var firstErr, unsupportedErr error
	for range parts {
		err := <-results
		if err == nil {
			continue
		}
		if firstErr == nil {
			firstErr = err
		}
		if errors.Is(err, errRangeUnsupported) && unsupportedErr == nil {
			unsupportedErr = err
		}
		cancelRanges()
	}
	wg.Wait()

	if unsupportedErr != nil {
		out.abort(root)
		completed = true
		return c.downloadFileSerialStaged(ctx, id, root, key, size, budget)
	}
	if firstErr != nil {
		return fmt.Errorf("download %s: %w", key, firstErr)
	}
	if err := out.commit(root, key); err != nil {
		return err
	}
	completed = true
	return nil
}

func (c *Client) downloadRangePart(ctx context.Context, id, key string, size int64, out *os.File, part byteRange, budget chan struct{}) error {
	if err := acquireTransferStream(ctx, budget); err != nil {
		return err
	}
	req, err := c.newFileContentRequest(ctx, id, key, formatByteRange(part))
	if err != nil {
		releaseTransferStream(budget)
		return err
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		releaseTransferStream(budget)
		return err
	}
	if resp.StatusCode != http.StatusPartialContent || !contentRangeMatches(resp.Header.Get("Content-Range"), part, size) {
		_ = resp.Body.Close()
		releaseTransferStream(budget)
		return fmt.Errorf("%w for bytes %d-%d (HTTP %d, Content-Range %q)", errRangeUnsupported, part.start, part.end, resp.StatusCode, resp.Header.Get("Content-Range"))
	}
	return copyRangeResponse(out, resp, part, budget)
}

func copyRangeResponse(out *os.File, resp *http.Response, part byteRange, budget chan struct{}) error {
	defer releaseTransferStream(budget)
	defer func() { _ = resp.Body.Close() }()

	want := part.end - part.start + 1
	written, err := copyAt(out, io.LimitReader(resp.Body, want), part.start)
	if err != nil {
		return err
	}
	if written != want {
		return fmt.Errorf("range bytes %d-%d wrote %d bytes, expected %d", part.start, part.end, written, want)
	}
	if _, err := io.CopyN(io.Discard, resp.Body, 1); err == nil {
		return fmt.Errorf("range bytes %d-%d returned more than %d bytes", part.start, part.end, want)
	} else if err != io.EOF {
		return err
	}
	return nil
}

func writeSerialBody(out *os.File, body io.Reader, size int64) error {
	if err := out.Truncate(0); err != nil {
		return fmt.Errorf("truncate file: %w", err)
	}
	written, err := copySequential(out, body)
	if err != nil {
		return fmt.Errorf("write file: %w", err)
	}
	if written != size {
		return fmt.Errorf("write file: wrote %d bytes, expected %d", written, size)
	}
	return nil
}

func getCopyBuf() *[]byte {
	bufp, ok := copyBufPool.Get().(*[]byte)
	if !ok {
		fresh := make([]byte, copyBufferSize)
		bufp = &fresh
	}
	return bufp
}

func copySequential(dst io.Writer, src io.Reader) (int64, error) {
	bufp := getCopyBuf()
	defer copyBufPool.Put(bufp)
	return io.CopyBuffer(dst, src, *bufp)
}

func copyAt(dst io.WriterAt, src io.Reader, offset int64) (int64, error) {
	bufp := getCopyBuf()
	defer copyBufPool.Put(bufp)

	var written int64
	for {
		n, readErr := src.Read(*bufp)
		if n > 0 {
			nw, writeErr := dst.WriteAt((*bufp)[:n], offset+written)
			written += int64(nw)
			if writeErr != nil {
				return written, writeErr
			}
			if nw != n {
				return written, io.ErrShortWrite
			}
		}
		if readErr == io.EOF {
			return written, nil
		}
		if readErr != nil {
			return written, readErr
		}
	}
}

func createDirectDownloadOutput(root *os.Root, key string) (*os.File, string, error) {
	rel := filepath.FromSlash(key)
	if dir := filepath.Dir(rel); dir != "." {
		if err := root.MkdirAll(dir, 0o755); err != nil {
			return nil, "", fmt.Errorf("create dir for %s: %w", key, err)
		}
	}
	out, err := root.Create(rel)
	if err != nil {
		return nil, "", fmt.Errorf("create file %s: %w", key, err)
	}
	return out, rel, nil
}

type downloadOutput struct {
	file         *os.File
	tempRel      string
	finalRel     string
	mode         os.FileMode
	preserveMode bool
	closed       bool
}

func createDownloadOutput(root *os.Root, key string) (*downloadOutput, error) {
	// os.Root operations reject any path escaping destdir, including
	// through symlinks and ".." elements in hostile file keys.
	rel := filepath.FromSlash(key)
	dir := filepath.Dir(rel)
	if dir != "." {
		if err := root.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create dir for %s: %w", key, err)
		}
	}

	var mode os.FileMode
	preserveMode := false
	if info, err := root.Lstat(rel); err == nil && info.Mode().IsRegular() {
		mode = info.Mode().Perm()
		if mode&0o222 == 0 {
			return nil, fmt.Errorf("replace read-only file %s: file is not writable", key)
		}
		preserveMode = true
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("inspect existing file %s: %w", key, err)
	}

	for range 10 {
		var randomBytes [8]byte
		if _, err := rand.Read(randomBytes[:]); err != nil {
			return nil, fmt.Errorf("create temporary name for %s: %w", key, err)
		}
		tempRel := filepath.Join(dir, fmt.Sprintf(".zenodo-download-%x", randomBytes[:]))
		file, err := root.OpenFile(tempRel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("create temporary file for %s: %w", key, err)
		}
		return &downloadOutput{file: file, tempRel: tempRel, finalRel: rel, mode: mode, preserveMode: preserveMode}, nil
	}
	return nil, fmt.Errorf("create temporary file for %s: too many name collisions", key)
}

func (out *downloadOutput) close() error {
	if out.closed {
		return nil
	}
	out.closed = true
	return out.file.Close()
}

func (out *downloadOutput) abort(root *os.Root) {
	_ = out.close()
	_ = root.Remove(out.tempRel)
}

func (out *downloadOutput) commit(root *os.Root, key string) error {
	if out.preserveMode {
		if err := out.file.Chmod(out.mode); err != nil {
			out.abort(root)
			return fmt.Errorf("chmod file %s: %w", key, err)
		}
	}
	if err := out.close(); err != nil {
		out.abort(root)
		return fmt.Errorf("close file %s: %w", key, err)
	}
	if err := root.Rename(out.tempRel, out.finalRel); err != nil {
		out.abort(root)
		return fmt.Errorf("rename file %s: %w", key, err)
	}
	return nil
}

func (c *Client) newFileContentRequest(ctx context.Context, id, key, rangeHeader string) (*http.Request, error) {
	downloadURL := fmt.Sprintf("%s/api/records/%s/files/%s/content", c.BaseURL, id, url.PathEscape(key))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request for %s: %w", key, err)
	}
	req.Header.Set("Authorization", c.bearerHeader())
	// Zenodo's content endpoint returns 406 for "application/octet-stream";
	// content negotiation only accepts the browser-style default.
	req.Header.Set("Accept", "*/*")
	if rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}
	return req, nil
}

func acquireTransferStream(ctx context.Context, budget chan struct{}) error {
	if budget == nil {
		return nil
	}
	select {
	case budget <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func releaseTransferStream(budget chan struct{}) {
	if budget != nil {
		<-budget
	}
}

type byteRange struct {
	start int64
	end   int64
}

func splitByteRanges(size int64, streams int) []byteRange {
	parts := make([]byteRange, 0, streams)
	base := size / int64(streams)
	extra := size % int64(streams)
	start := int64(0)
	for i := range streams {
		length := base
		if int64(i) < extra {
			length++
		}
		end := start + length - 1
		parts = append(parts, byteRange{start: start, end: end})
		start = end + 1
	}
	return parts
}

func rangeStreamCount(size int64) int {
	switch {
	case size >= 32*1024*1024:
		return 4
	case size >= 16*1024*1024:
		return 3
	default:
		return 2
	}
}

func formatByteRange(part byteRange) string {
	return fmt.Sprintf("bytes=%d-%d", part.start, part.end)
}

func contentRangeMatches(value string, part byteRange, total int64) bool {
	unit, spec, ok := strings.Cut(value, " ")
	if !ok || !strings.EqualFold(unit, "bytes") {
		return false
	}
	bounds, totalText, ok := strings.Cut(spec, "/")
	if !ok {
		return false
	}
	startText, endText, ok := strings.Cut(bounds, "-")
	if !ok {
		return false
	}
	start, err := strconv.ParseInt(startText, 10, 64)
	if err != nil {
		return false
	}
	end, err := strconv.ParseInt(endText, 10, 64)
	if err != nil {
		return false
	}
	contentTotal, err := strconv.ParseInt(totalText, 10, 64)
	if err != nil {
		return false
	}
	return start == part.start && end == part.end && contentTotal == total
}
