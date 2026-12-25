package zenodo

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// pagedTestServer serves paginated JSON like InvenioRDM, honoring page/size,
// tracking the max number of concurrent requests.
type pagedTestServer struct {
	*httptest.Server
	maxConcurrent atomic.Int32
	inflight      atomic.Int32
}

func newPagedTestServer(totalRecords int, latency time.Duration) *pagedTestServer {
	ps := &pagedTestServer{}
	ps.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := ps.inflight.Add(1)
		for {
			old := ps.maxConcurrent.Load()
			if cur <= old || ps.maxConcurrent.CompareAndSwap(old, cur) {
				break
			}
		}
		defer ps.inflight.Add(-1)

		if latency > 0 {
			time.Sleep(latency)
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		if page < 1 {
			page = 1
		}
		size, _ := strconv.Atoi(r.URL.Query().Get("size"))
		if size < 1 {
			size = 10
		}
		start := (page - 1) * size
		var hits []string
		for i := start; i < start+size && i < totalRecords; i++ {
			hits = append(hits, fmt.Sprintf(`{"id": "%d", "status": "published", "metadata": {"title": "R%d", "description": "d", "publication_date": "2026-01-15", "resource_type": {"type": "dataset"}}, "links": {"latest": ""}}`, 10000000+i, i))
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"hits": {"hits": [%s], "total": %d}}`, strings.Join(hits, ","), totalRecords)
	}))
	return ps
}

func TestListRecordsParallelOrderAndTotal(t *testing.T) {
	const total = 47 // 5 pages at the server's 10-per-page
	srv := newPagedTestServer(total, 5*time.Millisecond)
	t.Cleanup(srv.Close)

	c := NewClient(srv.URL, "tok")
	resp, err := c.ListRecords(context.Background())
	if err != nil {
		t.Fatalf("ListRecords: %v", err)
	}
	if resp.Hits.Total != total {
		t.Fatalf("Total = %d, want %d", resp.Hits.Total, total)
	}
	if len(resp.Hits.Hits) != total {
		t.Fatalf("len(Hits) = %d, want %d", len(resp.Hits.Hits), total)
	}
	for i, hit := range resp.Hits.Hits {
		want := fmt.Sprintf("%d", 10000000+i)
		if hit.ID != want {
			t.Fatalf("hit %d out of order: ID = %s, want %s", i, hit.ID, want)
		}
	}
}

func TestListRecordsParallelWorkerBound(t *testing.T) {
	srv := newPagedTestServer(200, 10*time.Millisecond)
	t.Cleanup(srv.Close)

	c := NewClient(srv.URL, "tok")
	if _, err := c.ListRecords(context.Background()); err != nil {
		t.Fatalf("ListRecords: %v", err)
	}
	if got := srv.maxConcurrent.Load(); got > paginationWorkers+1 {
		t.Fatalf("max concurrency %d exceeds bound %d", got, paginationWorkers+1)
	}
	if got := srv.maxConcurrent.Load(); got < 2 {
		t.Fatalf("max concurrency %d: pages were not fetched in parallel", got)
	}
}

func TestListRecordsSinglePage(t *testing.T) {
	// total covered by the first page: no further requests.
	srv := newPagedTestServer(7, 0)
	t.Cleanup(srv.Close)

	c := NewClient(srv.URL, "tok")
	resp, err := c.ListRecords(context.Background())
	if err != nil {
		t.Fatalf("ListRecords: %v", err)
	}
	if len(resp.Hits.Hits) != 7 || resp.Hits.Total != 7 {
		t.Fatalf("got %d/%d hits, want 7/7", len(resp.Hits.Hits), resp.Hits.Total)
	}
}

func TestListRecordsMissingTotal(t *testing.T) {
	// A total of zero with hits present is invalid: return the single page.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"hits": {"hits": [{"id": "1", "metadata": {"title": "t", "description": "d", "publication_date": "p", "resource_type": {"type": "dataset"}}, "links": {"latest": ""}}], "total": 0}}`)
	}))
	t.Cleanup(srv.Close)

	c := NewClient(srv.URL, "tok")
	resp, err := c.ListRecords(context.Background())
	if err != nil {
		t.Fatalf("ListRecords: %v", err)
	}
	if len(resp.Hits.Hits) != 1 {
		t.Fatalf("got %d hits, want 1", len(resp.Hits.Hits))
	}
}

func TestListRecordsEmpty(t *testing.T) {
	srv := newPagedTestServer(0, 0)
	t.Cleanup(srv.Close)

	c := NewClient(srv.URL, "tok")
	resp, err := c.ListRecords(context.Background())
	if err != nil {
		t.Fatalf("ListRecords: %v", err)
	}
	if len(resp.Hits.Hits) != 0 {
		t.Fatalf("got %d hits, want 0", len(resp.Hits.Hits))
	}
}

func TestListRecordsCancellation(t *testing.T) {
	srv := newPagedTestServer(500, 50*time.Millisecond)
	t.Cleanup(srv.Close)

	c := NewClient(srv.URL, "tok")
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := c.ListRecords(ctx)
		errCh <- err
	}()
	time.Sleep(80 * time.Millisecond)
	cancel()
	select {
	case err := <-errCh:
		if err == nil {
			t.Fatal("expected error after cancellation")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ListRecords did not return after cancellation")
	}
}

func TestListRecordsPageError(t *testing.T) {
	// Fail page 3 of a multi-page listing: the error must surface.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "3" {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"message":"boom"}`)
			return
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		if page < 1 {
			page = 1
		}
		start := (page - 1) * 10
		var hits []string
		for i := start; i < start+10 && i < 50; i++ {
			hits = append(hits, fmt.Sprintf(`{"id": "%d", "metadata": {"title": "t", "description": "d", "publication_date": "p", "resource_type": {"type": "dataset"}}, "links": {"latest": ""}}`, i))
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"hits": {"hits": [%s], "total": 50}}`, strings.Join(hits, ","))
	}))
	t.Cleanup(srv.Close)

	c := NewClient(srv.URL, "tok")
	c.Retries = 0
	if _, err := c.ListRecords(context.Background()); err == nil {
		t.Fatal("expected error from failing page")
	}
}

func TestListVersionsParallel(t *testing.T) {
	const total = 25
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/versions") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		if page < 1 {
			page = 1
		}
		size, _ := strconv.Atoi(r.URL.Query().Get("size"))
		if size < 1 {
			size = 10
		}
		start := (page - 1) * size
		var hits []string
		for i := start; i < start+size && i < total; i++ {
			hits = append(hits, fmt.Sprintf(`{"id": "%d", "metadata": {"title": "t", "description": "d", "publication_date": "p", "resource_type": {"type": "dataset"}}, "links": {"latest": ""}}`, 20000000+i))
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"hits": {"hits": [%s], "total": %d}}`, strings.Join(hits, ","), total)
	}))
	t.Cleanup(srv.Close)

	c := NewClient(srv.URL, "tok")
	resp, err := c.ListVersions(context.Background(), "123")
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if len(resp.Hits.Hits) != total || resp.Hits.Total != total {
		t.Fatalf("got %d/%d, want %d", len(resp.Hits.Hits), resp.Hits.Total, total)
	}
	for i, hit := range resp.Hits.Hits {
		want := fmt.Sprintf("%d", 20000000+i)
		if hit.ID != want {
			t.Fatalf("hit %d out of order: %s want %s", i, hit.ID, want)
		}
	}
}

func TestRetryAfterHTTPDate(t *testing.T) {
	resp := &http.Response{Header: http.Header{}}
	resp.Header.Set("Retry-After", time.Now().Add(5*time.Second).UTC().Format(http.TimeFormat))
	if got := parseRetryAfter(resp); got < 3*time.Second || got > 6*time.Second {
		t.Fatalf("HTTP-date Retry-After parsed as %v, want ~5s", got)
	}
	resp.Header.Set("Retry-After", time.Now().Add(600*time.Second).UTC().Format(http.TimeFormat))
	if got := parseRetryAfter(resp); got != 60*time.Second {
		t.Fatalf("HTTP-date cap = %v, want 60s", got)
	}
	resp.Header.Set("Retry-After", time.Now().Add(-time.Minute).UTC().Format(http.TimeFormat))
	if got := parseRetryAfter(resp); got != 0 {
		t.Fatalf("past HTTP-date = %v, want 0", got)
	}
}
