package zenodo

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

// newPagedBenchServer serves paginated user records with a fixed per-request
// latency, honoring ?page= and ?size= like the real InvenioRDM API.
func newPagedBenchServer(totalRecords int, latency time.Duration) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(latency)
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		if page < 1 {
			page = 1
		}
		size, _ := strconv.Atoi(r.URL.Query().Get("size"))
		if size < 1 {
			size = 10
		}
		start := (page - 1) * size
		hits := ""
		for i := start; i < start+size && i < totalRecords; i++ {
			if hits != "" {
				hits += ","
			}
			hits += fmt.Sprintf(`{"id": "%d", "status": "published", "metadata": {"title": "Record %d", "description": "d", "publication_date": "2026-01-15", "resource_type": {"type": "dataset"}, "creators": [{"person_or_org": {"type": "personal", "family_name": "A", "given_name": "B"}}]}, "links": {"latest": ""}}`, 10000000+i, i)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"hits": {"hits": [%s], "total": %d}}`, hits, totalRecords)
	}))
}

// BenchmarkTwentyPagesSequentialDo fetches 20 pages one after another through
// the executor, the pre-parallelization baseline at 25ms latency per page.
func BenchmarkTwentyPagesSequentialDo(b *testing.B) {
	const pages = 20
	srv := newPagedBenchServer(pages*10, 25*time.Millisecond)
	b.Cleanup(srv.Close)

	c := NewClient(srv.URL, "bench-token")
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		for p := 1; p <= pages; p++ {
			var sr SearchResponse
			if err := c.do(ctx, http.MethodGet, fmt.Sprintf("/api/user/records?page=%d&size=10", p), nil, &sr); err != nil {
				b.Fatal(err)
			}
		}
	}
}

// BenchmarkListRecordsTwentyPagesParallel measures the parallel-pagination
// ListRecords over the same 20-page, 25ms-per-page corpus.
func BenchmarkListRecordsTwentyPagesParallel(b *testing.B) {
	srv := newPagedBenchServer(200, 25*time.Millisecond)
	b.Cleanup(srv.Close)

	c := NewClient(srv.URL, "bench-token")
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		resp, err := c.ListRecords(ctx)
		if err != nil {
			b.Fatal(err)
		}
		if len(resp.Hits.Hits) != 200 {
			b.Fatalf("got %d hits, want 200", len(resp.Hits.Hits))
		}
	}
}
