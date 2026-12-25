package zenodo

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/thedavidweng/zenodo-cli/internal/testutil"
)

const benchLargeFileSize = 32 * 1024 * 1024

func newLargeFileBenchClient(b *testing.B, rangeSupport bool) *Client {
	b.Helper()
	fz := testutil.NewFakeZenodo("bench-token")
	fz.SetLatency(200 * time.Microsecond)
	fz.SetRangeSupport(rangeSupport)
	fz.SeedPublishedLargeFile("1", "large.bin", benchLargeFileSize)
	b.Cleanup(fz.Close)
	return NewClient(fz.URL(), "bench-token")
}

func openBenchRoot(b *testing.B) *os.Root {
	b.Helper()
	root, err := os.OpenRoot(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = root.Close() })
	return root
}

func BenchmarkDownloadLargeFileSerial(b *testing.B) {
	c := newLargeFileBenchClient(b, true)
	root := openBenchRoot(b)
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if err := c.downloadFileSerial(ctx, "1", root, "large.bin", benchLargeFileSize, nil); err != nil {
			b.Fatal(err)
		}
		if err := root.Remove("large.bin"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDownloadLargeFileRanged(b *testing.B) {
	fz := testutil.NewFakeZenodo("bench-token")
	fz.SetLatency(200 * time.Microsecond)
	fz.SetRangeSupport(true)
	fz.SeedPublishedLargeFile("1", "large.bin", benchLargeFileSize)
	b.Cleanup(fz.Close)

	c := NewClient(fz.URL(), "bench-token")
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if err := c.DownloadRecord(ctx, "1", b.TempDir()); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDownloadLargeFileRangeFallback(b *testing.B) {
	fz := testutil.NewFakeZenodo("bench-token")
	fz.SetLatency(200 * time.Microsecond)
	fz.SetRangeSupport(false)
	fz.SeedPublishedLargeFile("1", "large.bin", benchLargeFileSize)
	b.Cleanup(fz.Close)

	c := NewClient(fz.URL(), "bench-token")
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if err := c.DownloadRecord(ctx, "1", b.TempDir()); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDownloadManySmallFiles(b *testing.B) {
	fz := testutil.NewFakeZenodo("bench-token")
	files := make(map[string][]byte, 24)
	for i := range 24 {
		files[fmt.Sprintf("small-%02d.bin", i)] = []byte(fmt.Sprintf("%4096d", i))
	}
	fz.SeedPublishedFiles("1", files)
	b.Cleanup(fz.Close)

	c := NewClient(fz.URL(), "bench-token")
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if err := c.DownloadRecord(ctx, "1", b.TempDir()); err != nil {
			b.Fatal(err)
		}
	}
}
