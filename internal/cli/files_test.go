package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/thedavidweng/zenodo-cli/internal/model"
	"github.com/thedavidweng/zenodo-cli/internal/testutil"
	"github.com/thedavidweng/zenodo-cli/internal/zenodo"
)

// --- helper to find a subcommand of filesCmd ---
func filesSubcmd(name string) *cobra.Command {
	for _, c := range filesCmd.Commands() {
		if c.Name() == name {
			return c
		}
	}
	return nil
}

// --- Integration tests using FakeZenodo ---

func TestFilesUploadCommand(t *testing.T) {
	fz, cfgPath := setupFakeZenodoTest(t)
	client := newTestClient(fz)

	rec, err := client.CreateRecord(context.Background(), zenodo.RecordMetadata{
		Title: "Upload Target", Description: "upload test", PublicationDate: "2026-01-01",
		ResourceType: zenodo.ResourceType{Type: "dataset"},
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	tmpDir := t.TempDir()
	tmpFile := filepath.Join(tmpDir, "data.csv")
	if err := os.WriteFile(tmpFile, []byte("a,b\n1,2\n"), 0o644); err != nil {
		t.Fatalf("write temp file: %v", err)
	}

	out, err := runCmd(t, cfgPath, filesSubcmd("upload"), []string{rec.ID, tmpFile}, nil, nil)
	if err != nil {
		t.Fatalf("files upload: %v", err)
	}
	if !strings.Contains(out, "Uploaded") {
		t.Errorf("expected 'Uploaded' in output: %s", out)
	}
}

func TestFilesUploadMultipleFiles(t *testing.T) {
	fz, cfgPath := setupFakeZenodoTest(t)
	client := newTestClient(fz)

	rec, err := client.CreateRecord(context.Background(), zenodo.RecordMetadata{
		Title: "Multi Upload", Description: "multi", PublicationDate: "2026-01-01",
		ResourceType: zenodo.ResourceType{Type: "dataset"},
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	tmpDir := t.TempDir()
	filePaths := make([]string, 0, 2)
	for _, name := range []string{"a.csv", "b.csv"} {
		p := filepath.Join(tmpDir, name)
		if err := os.WriteFile(p, []byte("data"), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		filePaths = append(filePaths, p)
	}

	out, err := runCmd(t, cfgPath, filesSubcmd("upload"), append([]string{rec.ID}, filePaths...), nil, nil)
	if err != nil {
		t.Fatalf("files upload multiple: %v", err)
	}
	if !strings.Contains(out, "Uploaded") {
		t.Errorf("expected 'Uploaded' in output: %s", out)
	}
}

func TestRunFileBatchBoundedConcurrency(t *testing.T) {
	items := []string{"a", "b", "c", "d", "e", "f", "g", "h"}
	started := make(chan string, len(items))
	release := make(chan struct{})
	done := make(chan error, 1)

	go func() {
		done <- runFileBatch(context.Background(), items, 4, func(ctx context.Context, item string) error {
			started <- item
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()

	for range 4 {
		<-started
	}
	select {
	case item := <-started:
		t.Fatalf("fifth item %s started before a worker finished", item)
	case <-time.After(50 * time.Millisecond):
	}

	close(release)
	if err := <-done; err != nil {
		t.Fatalf("runFileBatch: %v", err)
	}
}

func TestRunFileBatchReportsExternalCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan string, 2)

	err := runFileBatch(ctx, []string{"first", "second"}, 1, func(_ context.Context, item string) error {
		started <- item
		if item == "first" {
			cancel()
		}
		return nil
	})

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("runFileBatch error = %v, want context canceled", err)
	}
	if item := <-started; item != "first" {
		t.Fatalf("first started item = %s, want first", item)
	}
	select {
	case item := <-started:
		t.Fatalf("%s started after external cancellation", item)
	default:
	}
}

func TestFilesUploadCancellationReturnsInterrupted(t *testing.T) {
	_, cfgPath := setupFakeZenodoTest(t)
	cmd := filesSubcmd("upload")
	resetFlags(cmd)

	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	app := &AppContext{
		ConfigFile: cfgPath,
		Profile:    "test",
		Timeout:    30 * time.Second,
		StartedAt:  time.Now(),
		RequestID:  "test-request",
	}
	ctx, cancel := context.WithCancel(WithAppContext(context.Background(), app))
	cancel()
	cmd.SetContext(ctx)

	err := cmd.RunE(cmd, []string{"record-id", "missing-file"})
	var cmdErr *model.CommandError
	if !errors.As(err, &cmdErr) {
		t.Fatalf("files upload error = %T %v, want CommandError", err, err)
	}
	if cmdErr.Code != model.ErrInterrupted {
		t.Fatalf("files upload error code = %s, want %s", cmdErr.Code, model.ErrInterrupted)
	}
}

func TestRunFileBatchCancelsActiveAndStopsQueuedItems(t *testing.T) {
	slowStarted := make(chan struct{})
	releaseSlow := make(chan struct{})
	slowCtxErr := make(chan error, 1)
	queuedCtxErr := make(chan error, 1)
	batchErr := errors.New("batch failure")
	done := make(chan error, 1)

	go func() {
		done <- runFileBatch(context.Background(), []string{"slow", "fail", "queued"}, 2, func(ctx context.Context, item string) error {
			switch item {
			case "slow":
				close(slowStarted)
				<-releaseSlow
				slowCtxErr <- ctx.Err()
				return nil
			case "fail":
				<-slowStarted
				return batchErr
			case "queued":
				queuedCtxErr <- ctx.Err()
				return nil
			default:
				return nil
			}
		})
	}()

	<-slowStarted
	<-time.After(50 * time.Millisecond)
	close(releaseSlow)

	if err := <-done; !errors.Is(err, batchErr) {
		t.Fatalf("runFileBatch error = %v, want %v", err, batchErr)
	}
	if err := <-slowCtxErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("active item context error = %v, want context canceled", err)
	}
	select {
	case err := <-queuedCtxErr:
		t.Fatalf("queued item started after the first error with context error %v", err)
	default:
	}
}

func TestFilesUploadConcurrentOrderedOutput(t *testing.T) {
	fz, cfgPath := setupFakeZenodoTest(t)
	client := newTestClient(fz)

	rec, err := client.CreateRecord(context.Background(), zenodo.RecordMetadata{
		Title: "Concurrent Upload", Description: "multi", PublicationDate: "2026-01-01",
		ResourceType: zenodo.ResourceType{Type: "dataset"},
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	tmpDir := t.TempDir()
	names := []string{"a.csv", "b.csv", "c.csv", "d.csv", "e.csv", "f.csv"}
	filePaths := make([]string, 0, len(names))
	for _, name := range names {
		p := filepath.Join(tmpDir, name)
		if err := os.WriteFile(p, []byte("data"), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		filePaths = append(filePaths, p)
	}

	out, err := runCmd(t, cfgPath, filesSubcmd("upload"), append([]string{rec.ID}, filePaths...), nil, nil)
	if err != nil {
		t.Fatalf("files upload concurrent: %v", err)
	}
	lastIndex := -1
	for _, name := range names {
		line := "Uploaded " + name
		index := strings.Index(out, line)
		if index == -1 {
			t.Fatalf("expected %q in output: %s", line, out)
		}
		if index < lastIndex {
			t.Fatalf("output lines out of argument order: %s", out)
		}
		lastIndex = index
	}

	uploaded, err := client.ListFiles(context.Background(), rec.ID)
	if err != nil {
		t.Fatalf("list uploaded: %v", err)
	}
	if len(uploaded) != len(names) {
		t.Fatalf("uploaded count = %d, want %d", len(uploaded), len(names))
	}
}

func TestFilesUploadJSONHasNoHumanOutput(t *testing.T) {
	fz, cfgPath := setupFakeZenodoTest(t)
	client := newTestClient(fz)

	rec, err := client.CreateRecord(context.Background(), zenodo.RecordMetadata{
		Title: "JSON Batch Upload", Description: "json", PublicationDate: "2026-01-01",
		ResourceType: zenodo.ResourceType{Type: "dataset"},
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	tmpDir := t.TempDir()
	tmpFile := filepath.Join(tmpDir, "data.json")
	if err := os.WriteFile(tmpFile, []byte(`{"key":"value"}`), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	out, err := runCmd(t, cfgPath, filesSubcmd("upload"), []string{rec.ID, tmpFile}, map[string]bool{"json": true}, nil)
	if err != nil {
		t.Fatalf("files upload --json: %v", err)
	}
	trimmed := strings.TrimSpace(out)
	if !strings.HasPrefix(trimmed, "{") || strings.Contains(trimmed, "Uploaded") {
		t.Fatalf("human output leaked into JSON output: %s", out)
	}
}

func TestFilesUploadDryRun(t *testing.T) {
	fz, cfgPath := setupFakeZenodoTest(t)
	client := newTestClient(fz)

	rec, err := client.CreateRecord(context.Background(), zenodo.RecordMetadata{
		Title: "Dry Upload", Description: "dry", PublicationDate: "2026-01-01",
		ResourceType: zenodo.ResourceType{Type: "dataset"},
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	tmpDir := t.TempDir()
	tmpFile := filepath.Join(tmpDir, "test.csv")
	if err := os.WriteFile(tmpFile, []byte("x"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	out, err := runCmd(t, cfgPath, filesSubcmd("upload"), []string{rec.ID, tmpFile}, map[string]bool{"dry-run": true}, nil)
	if err != nil {
		t.Fatalf("dry run upload: %v", err)
	}
	if !strings.Contains(out, "Would upload") {
		t.Errorf("expected 'Would upload' in output: %s", out)
	}
}

func TestFilesUploadJSON(t *testing.T) {
	fz, cfgPath := setupFakeZenodoTest(t)
	client := newTestClient(fz)

	rec, err := client.CreateRecord(context.Background(), zenodo.RecordMetadata{
		Title: "JSON Upload", Description: "json", PublicationDate: "2026-01-01",
		ResourceType: zenodo.ResourceType{Type: "dataset"},
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	tmpDir := t.TempDir()
	tmpFile := filepath.Join(tmpDir, "data.json")
	if err := os.WriteFile(tmpFile, []byte(`{"key":"value"}`), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	out, err := runCmd(t, cfgPath, filesSubcmd("upload"), []string{rec.ID, tmpFile}, map[string]bool{"json": true}, nil)
	if err != nil {
		t.Fatalf("files upload --json: %v", err)
	}
	if !strings.Contains(out, rec.ID) {
		t.Errorf("expected record ID in JSON output: %s", out)
	}
}

func TestFilesListCommand(t *testing.T) {
	fz, cfgPath := setupFakeZenodoTest(t)
	client := newTestClient(fz)

	rec, err := client.CreateRecord(context.Background(), zenodo.RecordMetadata{
		Title: "List Files", Description: "list", PublicationDate: "2026-01-01",
		ResourceType: zenodo.ResourceType{Type: "dataset"},
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	tmpDir := t.TempDir()
	tmpFile := filepath.Join(tmpDir, "myfile.txt")
	if err := os.WriteFile(tmpFile, []byte("hello"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := client.UploadFile(context.Background(), rec.ID, tmpFile); err != nil {
		t.Fatalf("upload: %v", err)
	}

	out, err := runCmd(t, cfgPath, filesSubcmd("list"), []string{rec.ID}, nil, nil)
	if err != nil {
		t.Fatalf("files list: %v", err)
	}
	if !strings.Contains(out, "myfile.txt") {
		t.Errorf("expected 'myfile.txt' in output: %s", out)
	}
}

func TestFilesListCommandJSON(t *testing.T) {
	fz, cfgPath := setupFakeZenodoTest(t)
	client := newTestClient(fz)

	rec, err := client.CreateRecord(context.Background(), zenodo.RecordMetadata{
		Title: "List JSON", Description: "json", PublicationDate: "2026-01-01",
		ResourceType: zenodo.ResourceType{Type: "dataset"},
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	tmpDir := t.TempDir()
	tmpFile := filepath.Join(tmpDir, "data.bin")
	if err := os.WriteFile(tmpFile, []byte("binary-data"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := client.UploadFile(context.Background(), rec.ID, tmpFile); err != nil {
		t.Fatalf("upload: %v", err)
	}

	out, err := runCmd(t, cfgPath, filesSubcmd("list"), []string{rec.ID}, map[string]bool{"json": true}, nil)
	if err != nil {
		t.Fatalf("files list --json: %v", err)
	}
	if !strings.Contains(out, "data.bin") {
		t.Errorf("expected 'data.bin' in JSON output: %s", out)
	}
}

func TestFilesListPublishedFiles(t *testing.T) {
	fz, cfgPath := setupFakeZenodoTest(t)
	client := newTestClient(fz)

	rec, err := client.CreateRecord(context.Background(), zenodo.RecordMetadata{
		Title: "Published Files", Description: "pub", PublicationDate: "2026-01-01",
		ResourceType: zenodo.ResourceType{Type: "dataset"},
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	tmpDir := t.TempDir()
	tmpFile := filepath.Join(tmpDir, "pub.txt")
	if err := os.WriteFile(tmpFile, []byte("published"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := client.UploadFile(context.Background(), rec.ID, tmpFile); err != nil {
		t.Fatalf("upload: %v", err)
	}
	_, err = client.PublishDraft(context.Background(), rec.ID)
	if err != nil {
		t.Fatalf("publish: %v", err)
	}

	out, err := runCmd(t, cfgPath, filesSubcmd("list"), []string{rec.ID}, nil, nil)
	if err != nil {
		t.Fatalf("files list published: %v", err)
	}
	if !strings.Contains(out, "pub.txt") {
		t.Errorf("expected 'pub.txt' in output: %s", out)
	}
}

func TestFilesDownloadCommand(t *testing.T) {
	fz, cfgPath := setupFakeZenodoTest(t)
	client := newTestClient(fz)

	rec, err := client.CreateRecord(context.Background(), zenodo.RecordMetadata{
		Title: "Download Me", Description: "download", PublicationDate: "2026-01-01",
		ResourceType: zenodo.ResourceType{Type: "dataset"},
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	tmpDir := t.TempDir()
	uploadFile := filepath.Join(tmpDir, "upload.txt")
	content := []byte("download content")
	if err := os.WriteFile(uploadFile, content, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := client.UploadFile(context.Background(), rec.ID, uploadFile); err != nil {
		t.Fatalf("upload: %v", err)
	}
	_, err = client.PublishDraft(context.Background(), rec.ID)
	if err != nil {
		t.Fatalf("publish: %v", err)
	}

	destDir := t.TempDir()
	cmd := filesSubcmd("download")
	out, err := runCmd(t, cfgPath, cmd, []string{rec.ID}, nil, map[string]string{"dest": destDir})
	if err != nil {
		t.Fatalf("files download: %v", err)
	}
	if !strings.Contains(out, "Downloaded") {
		t.Errorf("expected 'Downloaded' in output: %s", out)
	}

	downloaded := filepath.Join(destDir, "upload.txt")
	data, err := os.ReadFile(downloaded)
	if err != nil {
		t.Fatalf("read downloaded: %v", err)
	}
	if !bytes.Equal(data, content) {
		t.Errorf("content = %q, want %q", data, content)
	}
}

func TestFilesDownloadDryRun(t *testing.T) {
	fz, cfgPath := setupFakeZenodoTest(t)
	client := newTestClient(fz)

	rec, err := client.CreateRecord(context.Background(), zenodo.RecordMetadata{
		Title: "Dry Download", Description: "dry", PublicationDate: "2026-01-01",
		ResourceType: zenodo.ResourceType{Type: "dataset"},
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	out, err := runCmd(t, cfgPath, filesSubcmd("download"), []string{rec.ID}, map[string]bool{"dry-run": true}, nil)
	if err != nil {
		t.Fatalf("dry run download: %v", err)
	}
	if !strings.Contains(out, "Would download") {
		t.Errorf("expected 'Would download' in output: %s", out)
	}
}

func TestFilesDownloadJSON(t *testing.T) {
	fz, cfgPath := setupFakeZenodoTest(t)
	client := newTestClient(fz)

	rec, err := client.CreateRecord(context.Background(), zenodo.RecordMetadata{
		Title: "JSON Download", Description: "json", PublicationDate: "2026-01-01",
		ResourceType: zenodo.ResourceType{Type: "dataset"},
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	tmpDir := t.TempDir()
	tmpFile := filepath.Join(tmpDir, "f.txt")
	if err := os.WriteFile(tmpFile, []byte("x"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := client.UploadFile(context.Background(), rec.ID, tmpFile); err != nil {
		t.Fatalf("upload: %v", err)
	}
	_, err = client.PublishDraft(context.Background(), rec.ID)
	if err != nil {
		t.Fatalf("publish: %v", err)
	}

	destDir := t.TempDir()
	out, err := runCmd(t, cfgPath, filesSubcmd("download"), []string{rec.ID}, map[string]bool{"json": true}, map[string]string{"dest": destDir})
	if err != nil {
		t.Fatalf("files download --json: %v", err)
	}
	if !strings.Contains(out, rec.ID) {
		t.Errorf("expected record ID in JSON output: %s", out)
	}
}

func TestFilesDeleteCommand(t *testing.T) {
	fz, cfgPath := setupFakeZenodoTest(t)
	client := newTestClient(fz)

	rec, err := client.CreateRecord(context.Background(), zenodo.RecordMetadata{
		Title: "Delete File", Description: "delete", PublicationDate: "2026-01-01",
		ResourceType: zenodo.ResourceType{Type: "dataset"},
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	tmpDir := t.TempDir()
	tmpFile := filepath.Join(tmpDir, "todelete.txt")
	if err := os.WriteFile(tmpFile, []byte("delete me"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := client.UploadFile(context.Background(), rec.ID, tmpFile); err != nil {
		t.Fatalf("upload: %v", err)
	}

	out, err := runCmd(t, cfgPath, filesSubcmd("delete"), []string{rec.ID, "todelete.txt"}, map[string]bool{"confirm": true}, nil)
	if err != nil {
		t.Fatalf("files delete: %v", err)
	}
	if !strings.Contains(out, "Deleted") {
		t.Errorf("expected 'Deleted' in output: %s", out)
	}
}

func TestFilesDeleteDryRun(t *testing.T) {
	fz, cfgPath := setupFakeZenodoTest(t)
	client := newTestClient(fz)

	rec, err := client.CreateRecord(context.Background(), zenodo.RecordMetadata{
		Title: "Dry Delete File", Description: "dry", PublicationDate: "2026-01-01",
		ResourceType: zenodo.ResourceType{Type: "dataset"},
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	out, err := runCmd(t, cfgPath, filesSubcmd("delete"), []string{rec.ID, "file.txt"}, map[string]bool{"dry-run": true, "confirm": true}, nil)
	if err != nil {
		t.Fatalf("dry run delete: %v", err)
	}
	if !strings.Contains(out, "Would delete") {
		t.Errorf("expected 'Would delete' in output: %s", out)
	}
}

func TestFilesDeleteJSON(t *testing.T) {
	fz, cfgPath := setupFakeZenodoTest(t)
	client := newTestClient(fz)

	rec, err := client.CreateRecord(context.Background(), zenodo.RecordMetadata{
		Title: "Delete File JSON", Description: "json", PublicationDate: "2026-01-01",
		ResourceType: zenodo.ResourceType{Type: "dataset"},
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	tmpDir := t.TempDir()
	tmpFile := filepath.Join(tmpDir, "del.txt")
	if err := os.WriteFile(tmpFile, []byte("del"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := client.UploadFile(context.Background(), rec.ID, tmpFile); err != nil {
		t.Fatalf("upload: %v", err)
	}

	out, err := runCmd(t, cfgPath, filesSubcmd("delete"), []string{rec.ID, "del.txt"}, map[string]bool{"json": true, "confirm": true}, nil)
	if err != nil {
		t.Fatalf("files delete --json: %v", err)
	}
	if !strings.Contains(out, rec.ID) {
		t.Errorf("expected record ID in JSON output: %s", out)
	}
}

func TestFilesDeleteConcurrentOrderedOutput(t *testing.T) {
	fz, cfgPath := setupFakeZenodoTest(t)
	client := newTestClient(fz)

	rec, err := client.CreateRecord(context.Background(), zenodo.RecordMetadata{
		Title: "Concurrent Delete", Description: "multi", PublicationDate: "2026-01-01",
		ResourceType: zenodo.ResourceType{Type: "dataset"},
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	tmpDir := t.TempDir()
	names := []string{"a.txt", "b.txt", "c.txt", "d.txt", "e.txt", "f.txt"}
	for _, name := range names {
		p := filepath.Join(tmpDir, name)
		if err := os.WriteFile(p, []byte("data"), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		if err := client.UploadFile(context.Background(), rec.ID, p); err != nil {
			t.Fatalf("upload %s: %v", name, err)
		}
	}

	out, err := runCmd(t, cfgPath, filesSubcmd("delete"), append([]string{rec.ID}, names...), map[string]bool{"confirm": true}, nil)
	if err != nil {
		t.Fatalf("files delete concurrent: %v", err)
	}
	lastIndex := -1
	for _, name := range names {
		line := "Deleted " + name
		index := strings.Index(out, line)
		if index == -1 {
			t.Fatalf("expected %q in output: %s", line, out)
		}
		if index < lastIndex {
			t.Fatalf("output lines out of argument order: %s", out)
		}
		lastIndex = index
	}

	remaining, err := client.ListFiles(context.Background(), rec.ID)
	if err != nil {
		t.Fatalf("list remaining: %v", err)
	}
	if len(remaining) != 0 {
		t.Fatalf("remaining count = %d, want 0", len(remaining))
	}
}

func TestFilesDeleteJSONHasNoHumanOutput(t *testing.T) {
	fz, cfgPath := setupFakeZenodoTest(t)
	client := newTestClient(fz)

	rec, err := client.CreateRecord(context.Background(), zenodo.RecordMetadata{
		Title: "JSON Batch Delete", Description: "json", PublicationDate: "2026-01-01",
		ResourceType: zenodo.ResourceType{Type: "dataset"},
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	tmpDir := t.TempDir()
	tmpFile := filepath.Join(tmpDir, "del.txt")
	if err := os.WriteFile(tmpFile, []byte("del"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := client.UploadFile(context.Background(), rec.ID, tmpFile); err != nil {
		t.Fatalf("upload: %v", err)
	}

	out, err := runCmd(t, cfgPath, filesSubcmd("delete"), []string{rec.ID, "del.txt"}, map[string]bool{"json": true, "confirm": true}, nil)
	if err != nil {
		t.Fatalf("files delete --json: %v", err)
	}
	trimmed := strings.TrimSpace(out)
	if !strings.HasPrefix(trimmed, "{") || strings.Contains(trimmed, "Deleted") {
		t.Fatalf("human output leaked into JSON output: %s", out)
	}
}

func TestFilesInfoCommand(t *testing.T) {
	fz, cfgPath := setupFakeZenodoTest(t)
	client := newTestClient(fz)

	rec, err := client.CreateRecord(context.Background(), zenodo.RecordMetadata{
		Title: "File Info", Description: "info", PublicationDate: "2026-01-01",
		ResourceType: zenodo.ResourceType{Type: "dataset"},
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	tmpDir := t.TempDir()
	tmpFile := filepath.Join(tmpDir, "info.txt")
	if err := os.WriteFile(tmpFile, []byte("info content"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := client.UploadFile(context.Background(), rec.ID, tmpFile); err != nil {
		t.Fatalf("upload: %v", err)
	}

	out, err := runCmd(t, cfgPath, filesSubcmd("info"), []string{rec.ID, "info.txt"}, nil, nil)
	if err != nil {
		t.Fatalf("files info: %v", err)
	}
	if !strings.Contains(out, "info.txt") {
		t.Errorf("expected 'info.txt' in output: %s", out)
	}
}

func TestFilesInfoCommandJSON(t *testing.T) {
	fz, cfgPath := setupFakeZenodoTest(t)
	client := newTestClient(fz)

	rec, err := client.CreateRecord(context.Background(), zenodo.RecordMetadata{
		Title: "File Info JSON", Description: "json", PublicationDate: "2026-01-01",
		ResourceType: zenodo.ResourceType{Type: "dataset"},
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	tmpDir := t.TempDir()
	tmpFile := filepath.Join(tmpDir, "info.json")
	if err := os.WriteFile(tmpFile, []byte("json data"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := client.UploadFile(context.Background(), rec.ID, tmpFile); err != nil {
		t.Fatalf("upload: %v", err)
	}

	out, err := runCmd(t, cfgPath, filesSubcmd("info"), []string{rec.ID, "info.json"}, map[string]bool{"json": true}, nil)
	if err != nil {
		t.Fatalf("files info --json: %v", err)
	}
	if !strings.Contains(out, "info.json") {
		t.Errorf("expected 'info.json' in JSON output: %s", out)
	}
}

func TestFilesImportDryRun(t *testing.T) {
	fz, cfgPath := setupFakeZenodoTest(t)
	client := newTestClient(fz)

	rec, err := client.CreateRecord(context.Background(), zenodo.RecordMetadata{
		Title: "Dry Import", Description: "dry", PublicationDate: "2026-01-01",
		ResourceType: zenodo.ResourceType{Type: "dataset"},
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	out, err := runCmd(t, cfgPath, filesSubcmd("import"), []string{rec.ID}, map[string]bool{"dry-run": true}, nil)
	if err != nil {
		t.Fatalf("dry run import: %v", err)
	}
	if !strings.Contains(out, "Would import") {
		t.Errorf("expected 'Would import' in output: %s", out)
	}
}

func TestFilesImportCommand(t *testing.T) {
	fz, cfgPath := setupFakeZenodoTest(t)
	client := newTestClient(fz)

	rec, err := client.CreateRecord(context.Background(), zenodo.RecordMetadata{
		Title: "Import Target", Description: "import", PublicationDate: "2026-01-01",
		ResourceType: zenodo.ResourceType{Type: "dataset"},
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	// FakeZenodo doesn't implement /draft/actions/files-import.
	_, _ = runCmd(t, cfgPath, filesSubcmd("import"), []string{rec.ID}, nil, nil)
}

func TestFilesUploadMissingFile(t *testing.T) {
	fz, cfgPath := setupFakeZenodoTest(t)
	client := newTestClient(fz)

	rec, err := client.CreateRecord(context.Background(), zenodo.RecordMetadata{
		Title: "Missing File", Description: "missing", PublicationDate: "2026-01-01",
		ResourceType: zenodo.ResourceType{Type: "dataset"},
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	_, err = runCmd(t, cfgPath, filesSubcmd("upload"), []string{rec.ID, "/nonexistent/file.txt"}, nil, nil)
	if err == nil {
		t.Error("expected error for missing file")
	}
}

func TestFilesReadOnlyBlocksUpload(t *testing.T) {
	fz, cfgPath := setupFakeZenodoTest(t)
	client := newTestClient(fz)

	rec, err := client.CreateRecord(context.Background(), zenodo.RecordMetadata{
		Title: "RO Upload", Description: "ro", PublicationDate: "2026-01-01",
		ResourceType: zenodo.ResourceType{Type: "dataset"},
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	tmpDir := t.TempDir()
	tmpFile := filepath.Join(tmpDir, "x.txt")
	if err := os.WriteFile(tmpFile, []byte("x"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	_, err = runCmd(t, cfgPath, filesSubcmd("upload"), []string{rec.ID, tmpFile}, map[string]bool{"read-only": true}, nil)
	if err == nil {
		t.Error("expected error in read-only mode")
	}
}

func TestFilesReadOnlyBlocksDelete(t *testing.T) {
	fz, cfgPath := setupFakeZenodoTest(t)
	client := newTestClient(fz)

	rec, err := client.CreateRecord(context.Background(), zenodo.RecordMetadata{
		Title: "RO Delete", Description: "ro", PublicationDate: "2026-01-01",
		ResourceType: zenodo.ResourceType{Type: "dataset"},
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	_, err = runCmd(t, cfgPath, filesSubcmd("delete"), []string{rec.ID, "file.txt"}, map[string]bool{"confirm": true, "read-only": true}, nil)
	if err == nil {
		t.Error("expected error in read-only mode")
	}
}

func TestFilesDeleteWithoutConfirm(t *testing.T) {
	fz, cfgPath := setupFakeZenodoTest(t)
	client := newTestClient(fz)

	rec, err := client.CreateRecord(context.Background(), zenodo.RecordMetadata{
		Title: "No Confirm Delete", Description: "nc", PublicationDate: "2026-01-01",
		ResourceType: zenodo.ResourceType{Type: "dataset"},
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	_, err = runCmd(t, cfgPath, filesSubcmd("delete"), []string{rec.ID, "file.txt"}, nil, nil)
	if err == nil {
		t.Error("expected error when --confirm is missing")
	}
}

func TestFilesDownloadLatest(t *testing.T) {
	fz, cfgPath := setupFakeZenodoTest(t)
	client := newTestClient(fz)

	rec, err := client.CreateRecord(context.Background(), zenodo.RecordMetadata{
		Title: "Latest Test", Description: "latest", PublicationDate: "2026-01-01",
		ResourceType: zenodo.ResourceType{Type: "dataset"},
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	tmpDir := t.TempDir()
	tmpFile := filepath.Join(tmpDir, "v1.txt")
	if err := os.WriteFile(tmpFile, []byte("version 1"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := client.UploadFile(context.Background(), rec.ID, tmpFile); err != nil {
		t.Fatalf("upload: %v", err)
	}

	_, err = client.PublishDraft(context.Background(), rec.ID)
	if err != nil {
		t.Fatalf("publish: %v", err)
	}

	newVer, err := client.NewVersion(context.Background(), rec.ID)
	if err != nil {
		t.Fatalf("new version: %v", err)
	}

	tmpFile2 := filepath.Join(tmpDir, "v2.txt")
	if err := os.WriteFile(tmpFile2, []byte("version 2"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := client.UploadFile(context.Background(), newVer.ID, tmpFile2); err != nil {
		t.Fatalf("upload v2: %v", err)
	}

	_, err = client.PublishDraft(context.Background(), newVer.ID)
	if err != nil {
		t.Fatalf("publish v2: %v", err)
	}

	destDir := t.TempDir()
	cmd := filesSubcmd("download")
	out, err := runCmd(t, cfgPath, cmd, []string{rec.ID}, nil, map[string]string{"dest": destDir, "latest": "true"})
	if err != nil {
		t.Fatalf("files download --latest: %v", err)
	}
	if !strings.Contains(out, "Downloaded") {
		t.Errorf("expected 'Downloaded' in output: %s", out)
	}
}

func TestFilesImportJSON(t *testing.T) {
	fz, cfgPath := setupFakeZenodoTest(t)
	client := newTestClient(fz)

	rec, err := client.CreateRecord(context.Background(), zenodo.RecordMetadata{
		Title: "Import JSON", Description: "json", PublicationDate: "2026-01-01",
		ResourceType: zenodo.ResourceType{Type: "dataset"},
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	out, err := runCmd(t, cfgPath, filesSubcmd("import"), []string{rec.ID}, map[string]bool{"json": true}, nil)
	if err != nil {
		t.Fatalf("files import --json: %v", err)
	}
	if !strings.Contains(out, rec.ID) {
		t.Errorf("expected record ID in JSON output: %s", out)
	}
}

func BenchmarkFilesUploadBatch(b *testing.B) {
	fz := testutil.NewFakeZenodo(testToken)
	defer fz.Close()
	client := newTestClient(fz)

	tmpDir := b.TempDir()
	filePaths := make([]string, 0, 8)
	for i := range 8 {
		p := filepath.Join(tmpDir, fmt.Sprintf("bench-%d.dat", i))
		if err := os.WriteFile(p, bytes.Repeat([]byte("x"), 1024), 0o644); err != nil {
			b.Fatalf("write %s: %v", p, err)
		}
		filePaths = append(filePaths, p)
	}

	for _, workers := range []int{1, 4} {
		b.Run(fmt.Sprintf("workers=%d", workers), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				b.StopTimer()
				rec, err := client.CreateRecord(context.Background(), zenodo.RecordMetadata{
					Title: "Benchmark Upload", Description: "bench", PublicationDate: "2026-01-01",
					ResourceType: zenodo.ResourceType{Type: "dataset"},
				})
				if err != nil {
					b.Fatalf("seed: %v", err)
				}
				b.StartTimer()

				if err := runFileBatch(context.Background(), filePaths, workers, func(ctx context.Context, filePath string) error {
					return client.UploadFile(ctx, rec.ID, filePath)
				}); err != nil {
					b.Fatalf("upload batch: %v", err)
				}
			}
		})
	}
}
