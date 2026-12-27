package zenodo

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
)

// paginationWorkers bounds the parallel page fetches of listPagination.
const paginationWorkers = 5

// listPaginated fetches the first page of a paginated list endpoint, then
// fans out the remaining pages across a bounded worker pool when the
// reported total spans more hits than the first page returned. Pages are
// merged back in exact page order and Hits.Total is preserved. When the
// total is missing or invalid (zero, negative, or covered by the first
// page), the single-page response is returned as-is.
func (c *Client) listPaginated(ctx context.Context, basePath string) (SearchResponse, error) {
	var first SearchResponse
	if err := c.do(ctx, http.MethodGet, basePath, nil, &first); err != nil {
		return first, err
	}

	total := first.Hits.Total
	perPage := len(first.Hits.Hits)
	if perPage == 0 || total <= perPage {
		return first, nil
	}
	pages := (total + perPage - 1) / perPage

	sep := "?size="
	if strings.Contains(basePath, "?") {
		sep = "&size="
	}
	pagePrefix := basePath + sep + strconv.Itoa(perPage) + "&page="
	pageURL := func(p int) string {
		return pagePrefix + strconv.Itoa(p)
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	pagesHits := make([][]Record, pages)
	pagesHits[0] = first.Hits.Hits

	jobs := make(chan int)
	errCh := make(chan error, 1)
	var wg sync.WaitGroup
	workers := min(paginationWorkers, pages-1)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for p := range jobs {
				var sr SearchResponse
				if err := c.do(ctx, http.MethodGet, pageURL(p), nil, &sr); err != nil {
					select {
					case errCh <- err:
					default:
					}
					cancel()
					return
				}
				pagesHits[p-1] = sr.Hits.Hits
			}
		}()
	}

fed:
	for p := 2; p <= pages; p++ {
		select {
		case jobs <- p:
		case <-ctx.Done():
			break fed
		}
	}
	close(jobs)
	wg.Wait()

	select {
	case err := <-errCh:
		return SearchResponse{}, err
	default:
	}
	if err := ctx.Err(); err != nil {
		return SearchResponse{}, err
	}

	merged := first
	totalHits := 0
	for _, pageHits := range pagesHits {
		totalHits += len(pageHits)
	}
	hits := make([]Record, 0, totalHits)
	for _, pageHits := range pagesHits {
		hits = append(hits, pageHits...)
	}
	merged.Hits.Hits = hits
	merged.Hits.Total = total
	return merged, nil
}

// doRecord performs a request expecting a single Record in the response.
func (c *Client) doRecord(ctx context.Context, method, path string, body any) (*Record, error) {
	var rec Record
	if err := c.do(ctx, method, path, body, &rec); err != nil {
		return nil, err
	}
	return &rec, nil
}

// ListRecords returns records owned by the authenticated user, fetching
// all pages in parallel when the total spans multiple pages.
func (c *Client) ListRecords(ctx context.Context) (SearchResponse, error) {
	return c.listPaginated(ctx, "/api/user/records")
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
	return c.doRecord(ctx, http.MethodPost, "/api/records", map[string]any{"metadata": meta})
}

// GetRecord retrieves a published record by ID.
func (c *Client) GetRecord(ctx context.Context, id string) (*Record, error) {
	return c.doRecord(ctx, http.MethodGet, "/api/records/"+id, nil)
}

// GetDraft retrieves a draft record by ID.
func (c *Client) GetDraft(ctx context.Context, id string) (*Record, error) {
	return c.doRecord(ctx, http.MethodGet, "/api/records/"+id+"/draft", nil)
}

// DeleteDraft deletes a draft record by ID.
func (c *Client) DeleteDraft(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/api/records/"+id+"/draft", nil, nil)
}

// PublishDraft publishes a draft record.
func (c *Client) PublishDraft(ctx context.Context, id string) (*Record, error) {
	return c.doRecord(ctx, http.MethodPost, "/api/records/"+id+"/draft/actions/publish", nil)
}

// NewVersion creates a new draft version of an existing record.
func (c *Client) NewVersion(ctx context.Context, id string) (*Record, error) {
	return c.doRecord(ctx, http.MethodPost, "/api/records/"+id+"/versions", nil)
}

// ListVersions returns all versions of a record, fetching all pages in
// parallel when the total spans multiple pages.
func (c *Client) ListVersions(ctx context.Context, id string) (SearchResponse, error) {
	return c.listPaginated(ctx, "/api/records/"+id+"/versions")
}

// ReserveDOI reserves a DOI for a draft record.
func (c *Client) ReserveDOI(ctx context.Context, id string) (*Record, error) {
	return c.doRecord(ctx, http.MethodPost, "/api/records/"+id+"/draft/pids/doi", nil)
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
	latestRec, err := c.doRecord(ctx, http.MethodGet, "/api/records/"+id+"/versions/latest", nil)
	if err != nil {
		return "", fmt.Errorf("resolve latest: %w", err)
	}
	return latestRec.ID, nil
}
