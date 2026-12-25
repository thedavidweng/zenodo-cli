package cli

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/cobra"
)

const benchAPILatency = 20 * time.Millisecond

func benchConfig(b *testing.B, serverURL string) string {
	b.Helper()
	path := filepath.Join(b.TempDir(), "config.yaml")
	content := fmt.Sprintf(`current_profile: test
profiles:
  test:
    token: %s
    base_url: %s
`, testToken, serverURL)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		b.Fatalf("write config: %v", err)
	}
	return path
}

func benchFallbackServer(b *testing.B) *httptest.Server {
	b.Helper()
	mux := http.NewServeMux()
	respond := func(w http.ResponseWriter, status int, body string) {
		time.Sleep(benchAPILatency)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
	mux.HandleFunc("/api/records/bench/draft/files", func(w http.ResponseWriter, _ *http.Request) {
		respond(w, http.StatusNotFound, `{"message":"no draft"}`)
	})
	mux.HandleFunc("/api/records/bench/files", func(w http.ResponseWriter, _ *http.Request) {
		respond(w, http.StatusOK, `{"entries":[{"key":"data.csv","size":12,"checksum":"md5:test"}]}`)
	})
	mux.HandleFunc("/api/records/bench/draft", func(w http.ResponseWriter, _ *http.Request) {
		respond(w, http.StatusNotFound, `{"message":"no draft"}`)
	})
	mux.HandleFunc("/api/records/bench", func(w http.ResponseWriter, _ *http.Request) {
		respond(w, http.StatusOK, `{"id":"bench","metadata":{"title":"Published benchmark","description":"bench","publication_date":"2026-01-01","resource_type":{"type":"dataset"}},"status":"published","created":"2026-01-01T00:00:00Z","updated":"2026-01-01T00:00:00Z"}`)
	})
	server := httptest.NewServer(mux)
	b.Cleanup(server.Close)
	return server
}

func runBenchCommand(b *testing.B, cfgPath string, cmd *cobra.Command, args []string) {
	b.Helper()
	app := &AppContext{
		ConfigFile: cfgPath,
		Profile:    "test",
		Timeout:    30 * time.Second,
		Retries:    0,
		StartedAt:  time.Now(),
		RequestID:  "bench-request",
	}
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetContext(WithAppContext(context.Background(), app))
	if err := cmd.RunE(cmd, args); err != nil {
		b.Fatalf("%s: %v", cmd.Name(), err)
	}
}

func BenchmarkRecordsShowPublishedFallback(b *testing.B) {
	server := benchFallbackServer(b)
	cfgPath := benchConfig(b, server.URL)
	cmd := recordsSubcmd("show")
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		runBenchCommand(b, cfgPath, cmd, []string{"bench"})
	}
}

func BenchmarkFilesListPublishedFallback(b *testing.B) {
	server := benchFallbackServer(b)
	cfgPath := benchConfig(b, server.URL)
	cmd := filesSubcmd("list")
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		runBenchCommand(b, cfgPath, cmd, []string{"bench"})
	}
}

func BenchmarkRunFileBatch(b *testing.B) {
	items := make([]string, 16)
	for i := range items {
		items[i] = fmt.Sprintf("item-%d", i)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if err := runFileBatch(context.Background(), items, 4, func(context.Context, string) error {
			time.Sleep(time.Millisecond)
			return nil
		}); err != nil {
			b.Fatal(err)
		}
	}
}
