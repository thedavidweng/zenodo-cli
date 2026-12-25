package zenodo

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

type rangeServerMode int

const (
	rangeServerHonorsRanges rangeServerMode = iota
	rangeServerIgnoresRanges
	rangeServerMismatchesRanges
	rangeServerShortRanges
	rangeServerLongRanges
)

type rangeCapture struct {
	mu     sync.Mutex
	values []string
}

func (c *rangeCapture) add(value string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.values = append(c.values, value)
}

func (c *rangeCapture) all() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.values...)
}

func newRangeTestServer(t *testing.T, content []byte, mode rangeServerMode) (*httptest.Server, *rangeCapture, *atomic.Int32) {
	t.Helper()
	capture := &rangeCapture{}
	requests := &atomic.Int32{}
	recordJSON := fmt.Sprintf(`{"id":"1","status":"published","metadata":{"title":"t"},"files":[{"key":"large.bin","size":%d}]}`, len(content))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/content") {
			requests.Add(1)
			rangeHeader := r.Header.Get("Range")
			capture.add(rangeHeader)
			if mode == rangeServerIgnoresRanges || rangeHeader == "" {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(content)
				return
			}

			var start, end int64
			if _, err := fmt.Sscanf(rangeHeader, "bytes=%d-%d", &start, &end); err != nil {
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
			if mode == rangeServerMismatchesRanges {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", end-start, len(content)+1))
			} else {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(content)))
			}
			w.WriteHeader(http.StatusPartialContent)
			switch mode {
			case rangeServerShortRanges:
				_, _ = w.Write(content[start:end])
			case rangeServerLongRanges:
				_, _ = w.Write(content[start : end+1])
				_, _ = w.Write([]byte{0})
			default:
				_, _ = w.Write(content[start : end+1])
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(recordJSON))
	}))
	t.Cleanup(srv.Close)
	return srv, capture, requests
}

func deterministicTestContent() []byte {
	size := 8*1024*1024 + 123
	content := make([]byte, size)
	for i := range content {
		content[i] = byte((i/4096 + i%251) % 256)
	}
	return content
}

func downloadLargeTestRecord(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	destDir := t.TempDir()
	client := NewClient(srv.URL, "token")
	if err := client.DownloadRecord(context.Background(), "1", destDir); err != nil {
		t.Fatalf("DownloadRecord: %v", err)
	}
	return filepath.Join(destDir, "large.bin")
}

func TestDownloadLargeFileUsesRanges(t *testing.T) {
	content := deterministicTestContent()
	srv, capture, requests := newRangeTestServer(t, content, rangeServerHonorsRanges)

	path := downloadLargeTestRecord(t, srv)
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read download: %v", err)
	}
	if !bytes.Equal(got, content) {
		t.Fatal("downloaded content differs from source")
	}
	if got, want := requests.Load(), int32(2); got != want {
		t.Fatalf("content requests = %d, want %d", got, want)
	}
	for _, value := range capture.all() {
		if !strings.HasPrefix(value, "bytes=") {
			t.Fatalf("content request missing byte range: %q", value)
		}
	}
}

func TestDownloadLargeFileFallsBackWhenRangeIgnored(t *testing.T) {
	content := deterministicTestContent()
	srv, capture, requests := newRangeTestServer(t, content, rangeServerIgnoresRanges)

	path := downloadLargeTestRecord(t, srv)
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read download: %v", err)
	}
	if !bytes.Equal(got, content) {
		t.Fatal("downloaded content differs from source")
	}
	if got, want := requests.Load(), int32(1); got != want {
		t.Fatalf("content requests = %d, want reused 200 response in 1 request", got)
	}
	if values := capture.all(); len(values) != 1 || !strings.HasPrefix(values[0], "bytes=") {
		t.Fatalf("range probe headers = %#v", values)
	}
}

func TestDownloadLargeFileFallsBackOnMismatchedRange(t *testing.T) {
	content := deterministicTestContent()
	srv, _, requests := newRangeTestServer(t, content, rangeServerMismatchesRanges)

	path := downloadLargeTestRecord(t, srv)
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read download: %v", err)
	}
	if !bytes.Equal(got, content) {
		t.Fatal("downloaded content differs from source")
	}
	if got, want := requests.Load(), int32(2); got != want {
		t.Fatalf("content requests = %d, want range probe plus serial fallback in 2 requests", got)
	}
}

func TestDownloadLargeFileHTTPErrorCleansOutput(t *testing.T) {
	const size = 8 * 1024 * 1024
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/content") {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"id":"1","status":"published","metadata":{"title":"t"},"files":[{"key":"large.bin","size":%d}]}`, size)
	}))
	t.Cleanup(srv.Close)

	destDir := t.TempDir()
	client := NewClient(srv.URL, "token")
	client.Retries = 0
	if err := client.DownloadRecord(context.Background(), "1", destDir); err == nil {
		t.Fatal("expected download error")
	}
	if _, err := os.Stat(filepath.Join(destDir, "large.bin")); !os.IsNotExist(err) {
		t.Fatalf("partial large file should be removed, stat error = %v", err)
	}
}

func TestDownloadLargeFileCorruptRangeCleansOutput(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode rangeServerMode
	}{
		{"short", rangeServerShortRanges},
		{"overlong", rangeServerLongRanges},
	} {
		t.Run(tc.name, func(t *testing.T) {
			content := deterministicTestContent()
			srv, _, _ := newRangeTestServer(t, content, tc.mode)
			destDir := t.TempDir()
			client := NewClient(srv.URL, "token")
			if err := client.DownloadRecord(context.Background(), "1", destDir); err == nil {
				t.Fatal("expected corrupt range error")
			}
			if _, err := os.Stat(filepath.Join(destDir, "large.bin")); !os.IsNotExist(err) {
				t.Fatalf("corrupt large file should be removed, stat error = %v", err)
			}
		})
	}
}

func TestDownloadLargeFileProbeErrorPreservesExisting(t *testing.T) {
	const size = 8 * 1024 * 1024
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/content") {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"id":"1","status":"published","metadata":{"title":"t"},"files":[{"key":"large.bin","size":%d}]}`, size)
	}))
	t.Cleanup(srv.Close)

	destDir := t.TempDir()
	target := filepath.Join(destDir, "large.bin")
	oldContent := []byte("existing download")
	if err := os.WriteFile(target, oldContent, 0o644); err != nil {
		t.Fatal(err)
	}
	client := NewClient(srv.URL, "token")
	client.Retries = 0
	if err := client.DownloadRecord(context.Background(), "1", destDir); err == nil {
		t.Fatal("expected download error")
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read existing download: %v", err)
	}
	if !bytes.Equal(got, oldContent) {
		t.Fatal("failed probe replaced existing download")
	}
}

func TestDownloadLargeFileFallbackPreservesHardLinkedFile(t *testing.T) {
	content := deterministicTestContent()
	srv, _, _ := newRangeTestServer(t, content, rangeServerMismatchesRanges)
	destDir := t.TempDir()
	linkedPath := filepath.Join(destDir, "linked.bin")
	target := filepath.Join(destDir, "large.bin")
	oldContent := []byte("existing hard-linked content")
	if err := os.WriteFile(linkedPath, oldContent, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(linkedPath, target); err != nil {
		t.Fatalf("create hard link: %v", err)
	}

	client := NewClient(srv.URL, "token")
	if err := client.DownloadRecord(context.Background(), "1", destDir); err != nil {
		t.Fatalf("DownloadRecord: %v", err)
	}
	gotLinked, err := os.ReadFile(linkedPath)
	if err != nil {
		t.Fatalf("read hard-linked file: %v", err)
	}
	if !bytes.Equal(gotLinked, oldContent) {
		t.Fatal("fallback modified another hard link to the original file")
	}
	gotTarget, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read download: %v", err)
	}
	if !bytes.Equal(gotTarget, content) {
		t.Fatal("downloaded content differs from source")
	}
}

func TestDownloadLargeFileFallbackPreservesSymlinkTarget(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires additional Windows privileges")
	}
	content := deterministicTestContent()
	srv, _, _ := newRangeTestServer(t, content, rangeServerMismatchesRanges)
	destDir := t.TempDir()
	linkedPath := filepath.Join(destDir, "linked.bin")
	target := filepath.Join(destDir, "large.bin")
	oldContent := []byte("existing symlinked content")
	if err := os.WriteFile(linkedPath, oldContent, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("linked.bin", target); err != nil {
		t.Fatalf("create symlink: %v", err)
	}

	client := NewClient(srv.URL, "token")
	if err := client.DownloadRecord(context.Background(), "1", destDir); err != nil {
		t.Fatalf("DownloadRecord: %v", err)
	}
	gotLinked, err := os.ReadFile(linkedPath)
	if err != nil {
		t.Fatalf("read symlink target: %v", err)
	}
	if !bytes.Equal(gotLinked, oldContent) {
		t.Fatal("fallback modified the original symlink target")
	}
	gotTarget, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read download: %v", err)
	}
	if !bytes.Equal(gotTarget, content) {
		t.Fatal("downloaded content differs from source")
	}
}

func TestDownloadRedownloadPreservesExecutePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not preserve Unix execute permission bits")
	}
	content := deterministicTestContent()
	srv, _, _ := newRangeTestServer(t, content, rangeServerHonorsRanges)
	destDir := t.TempDir()
	target := filepath.Join(destDir, "large.bin")
	if err := os.WriteFile(target, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}

	client := NewClient(srv.URL, "token")
	if err := client.DownloadRecord(context.Background(), "1", destDir); err != nil {
		t.Fatalf("DownloadRecord: %v", err)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o755 {
		t.Fatalf("download mode = %o, want 755", got)
	}
}

func TestDownloadRedownloadRejectsReadOnlyFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows read-only file replacement semantics differ")
	}
	content := deterministicTestContent()
	srv, _, _ := newRangeTestServer(t, content, rangeServerHonorsRanges)
	destDir := t.TempDir()
	target := filepath.Join(destDir, "large.bin")
	oldContent := []byte("protected download")
	if err := os.WriteFile(target, oldContent, 0o444); err != nil {
		t.Fatal(err)
	}

	client := NewClient(srv.URL, "token")
	if err := client.DownloadRecord(context.Background(), "1", destDir); err == nil {
		t.Fatal("expected read-only replacement error")
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read protected download: %v", err)
	}
	if !bytes.Equal(got, oldContent) {
		t.Fatal("read-only download was replaced")
	}
}

func TestDownloadRedownloadIgnoresSymlinkTargetPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires additional Windows privileges")
	}
	content := deterministicTestContent()
	srv, _, _ := newRangeTestServer(t, content, rangeServerHonorsRanges)
	destDir := t.TempDir()
	linkedPath := filepath.Join(destDir, "linked.bin")
	target := filepath.Join(destDir, "large.bin")
	if err := os.WriteFile(linkedPath, []byte("protected target"), 0o555); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("linked.bin", target); err != nil {
		t.Fatalf("create symlink: %v", err)
	}

	client := NewClient(srv.URL, "token")
	if err := client.DownloadRecord(context.Background(), "1", destDir); err != nil {
		t.Fatalf("DownloadRecord: %v", err)
	}
	gotLinked, err := os.ReadFile(linkedPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotLinked) != "protected target" {
		t.Fatal("download modified the symlink target")
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o111 != 0 {
		t.Fatalf("replacement inherited execute permissions from symlink target: %o", info.Mode().Perm())
	}
}

func TestDownloadSmallFileDoesNotRequestRange(t *testing.T) {
	content := []byte("small file")
	srv, capture, _ := newRangeTestServer(t, content, rangeServerHonorsRanges)

	path := downloadLargeTestRecord(t, srv)
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read download: %v", err)
	}
	if !bytes.Equal(got, content) {
		t.Fatal("downloaded content differs from source")
	}
	for _, value := range capture.all() {
		if value != "" {
			t.Fatalf("small file request unexpectedly sent Range %q", value)
		}
	}
}

func TestContentRangeMatches(t *testing.T) {
	part := byteRange{start: 10, end: 19}
	if !contentRangeMatches("bytes 10-19/100", part, 100) {
		t.Fatal("valid matching Content-Range rejected")
	}
	for _, value := range []string{"bytes 11-19/100", "bytes 10-20/100", "bytes 10-19/99", "bytes 10-19/*", "items 10-19/100"} {
		if contentRangeMatches(value, part, 100) {
			t.Fatalf("invalid Content-Range accepted: %q", value)
		}
	}
}

func TestSplitByteRanges(t *testing.T) {
	parts := splitByteRanges(10, 3)
	want := []byteRange{{0, 3}, {4, 6}, {7, 9}}
	if len(parts) != len(want) {
		t.Fatalf("len(parts) = %d, want %d", len(parts), len(want))
	}
	for i := range want {
		if parts[i] != want[i] {
			t.Fatalf("parts[%d] = %+v, want %+v", i, parts[i], want[i])
		}
	}
}

func BenchmarkContentRangeParse(b *testing.B) {
	part := byteRange{start: 0, end: 1023}
	b.ReportAllocs()
	for b.Loop() {
		if !contentRangeMatches("bytes 0-1023/1048576", part, 1048576) {
			b.Fatal("no match")
		}
	}
}

func TestRangeStreamCount(t *testing.T) {
	for _, tc := range []struct {
		size int64
		want int
	}{
		{8 * 1024 * 1024, 2},
		{16 * 1024 * 1024, 3},
		{32 * 1024 * 1024, 4},
	} {
		if got := rangeStreamCount(tc.size); got != tc.want {
			t.Errorf("rangeStreamCount(%d) = %d, want %d", tc.size, got, tc.want)
		}
	}
}
