package zenodo

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDoJSONRawBodiesPreserveBytes(t *testing.T) {
	spaced := `{ "z" : 1, "a" : 2 }`
	for _, tc := range []struct {
		name string
		body any
		want string
	}{
		{"raw message", json.RawMessage(spaced), spaced},
		{"bytes", []byte(`{"z":1}`), `{"z":1}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gotCh := make(chan string, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Errorf("read body: %v", err)
				}
				gotCh <- string(body)
				w.WriteHeader(http.StatusNoContent)
			}))
			t.Cleanup(srv.Close)

			c := NewClient(srv.URL, "token")
			if err := c.doJSON(context.Background(), http.MethodPost, "/api/raw", "", "", tc.body, nil); err != nil {
				t.Fatalf("doJSON: %v", err)
			}
			if got := <-gotCh; got != tc.want {
				t.Fatalf("body = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestHandleResponseRawMessage(t *testing.T) {
	body := " \t{ \"a\" : 1, \"b\" : [true, null] }\n"
	want := `{ "a" : 1, "b" : [true, null] }`
	resp := &http.Response{
		StatusCode:    http.StatusOK,
		Body:          io.NopCloser(strings.NewReader(body)),
		ContentLength: int64(len(body)),
	}
	var raw json.RawMessage
	c := NewClient("http://example.invalid", "token")
	if err := c.handleResponse(resp, &raw); err != nil {
		t.Fatalf("handleResponse: %v", err)
	}
	if string(raw) != want {
		t.Fatalf("raw = %q, want %q", raw, want)
	}
}

func TestHandleResponseErrorBodyLimit(t *testing.T) {
	body := strings.Repeat("x", 70<<10)
	resp := &http.Response{
		StatusCode:    http.StatusInternalServerError,
		Body:          io.NopCloser(strings.NewReader(body)),
		ContentLength: int64(len(body)),
	}
	c := NewClient("http://example.invalid", "token")
	err := c.handleResponse(resp, nil)
	if err == nil {
		t.Fatal("expected error")
	}
	apiErr, ok := err.(*APIError)
	if !ok {
		t.Fatalf("error type = %T, want *APIError", err)
	}
	if got := len(apiErr.Message); got != 64<<10 {
		t.Fatalf("error message length = %d, want %d", got, 64<<10)
	}
}

func TestFileMetadataRequestsEscapeFilename(t *testing.T) {
	requestURIs := make(chan string, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestURIs <- r.URL.RequestURI()
		if r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"key":"a?b","size":1}`))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)

	c := NewClient(srv.URL, "token")
	ctx := context.Background()
	if _, err := c.GetFile(ctx, "1", "a?b"); err != nil {
		t.Fatalf("GetFile: %v", err)
	}
	if err := c.DeleteFile(ctx, "1", "a?b"); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}
	want := "/api/records/1/draft/files/a%3Fb"
	for range 2 {
		if got := <-requestURIs; got != want {
			t.Fatalf("request URI = %q, want %q", got, want)
		}
	}
}
