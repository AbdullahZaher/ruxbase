package apis

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/hook"
	"github.com/AbdullahZaher/ruxbase/tools/router"
)

// runGzipTestHandler executes the gzip middleware followed by action
// and returns the recorded response.
func runGzipTestHandler(t *testing.T, config GzipConfig, acceptEncoding string, action func(e *core.RequestEvent) error) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if acceptEncoding != "" {
		req.Header.Set("Accept-Encoding", acceptEncoding)
	}

	rec := httptest.NewRecorder()
	e := &core.RequestEvent{Event: router.Event{Request: req, Response: rec}}

	var h hook.Hook[*core.RequestEvent]
	h.Bind(GzipWithConfig(config))

	if err := h.Trigger(e, action); err != nil {
		t.Fatal(err)
	}

	return rec
}

// decodeGzipTestBody returns the decompressed body of a gzip encoded response.
func decodeGzipTestBody(t *testing.T, body []byte) string {
	t.Helper()

	zr, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("Expected gzip body, got %q: %v", body, err)
	}
	defer zr.Close()

	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}

	return string(out)
}

func TestGzipCompressesResponseBody(t *testing.T) {
	t.Parallel()

	rec := runGzipTestHandler(t, GzipConfig{}, "gzip, deflate", func(e *core.RequestEvent) error {
		_, err := e.Response.Write([]byte("hello world"))
		return err
	})

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected status 200, got %d", rec.Code)
	}
	if enc := rec.Header().Get("Content-Encoding"); enc != "gzip" {
		t.Fatalf("Expected Content-Encoding gzip, got %q", enc)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Fatalf("Expected detected Content-Type, got %q", ct)
	}
	if vary := rec.Header().Values("Vary"); !strings.Contains(strings.Join(vary, ","), "Accept-Encoding") {
		t.Fatalf("Expected Vary Accept-Encoding, got %v", vary)
	}
	if body := decodeGzipTestBody(t, rec.Body.Bytes()); body != "hello world" {
		t.Fatalf("Expected decompressed body %q, got %q", "hello world", body)
	}
}

func TestGzipCompressesMultipleWrites(t *testing.T) {
	t.Parallel()

	rec := runGzipTestHandler(t, GzipConfig{}, "gzip", func(e *core.RequestEvent) error {
		e.Response.Header().Set("Content-Type", "text/plain")
		if _, err := e.Response.Write([]byte("part1")); err != nil {
			return err
		}
		_, err := e.Response.Write([]byte("part2"))
		return err
	})

	if enc := rec.Header().Get("Content-Encoding"); enc != "gzip" {
		t.Fatalf("Expected Content-Encoding gzip, got %q", enc)
	}
	if body := decodeGzipTestBody(t, rec.Body.Bytes()); body != "part1part2" {
		t.Fatalf("Expected decompressed body %q, got %q", "part1part2", body)
	}
}

func TestGzipSkipsResponseWithoutAcceptEncoding(t *testing.T) {
	t.Parallel()

	rec := runGzipTestHandler(t, GzipConfig{}, "", func(e *core.RequestEvent) error {
		return e.String(200, "hello world")
	})

	if enc := rec.Header().Get("Content-Encoding"); enc != "" {
		t.Fatalf("Expected no Content-Encoding, got %q", enc)
	}
	if body := rec.Body.String(); body != "hello world" {
		t.Fatalf("Expected plain body %q, got %q", "hello world", body)
	}
}

func TestGzipMinLengthThreshold(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("a", 200)

	scenarios := []struct {
		name            string
		body            string
		expectEncoded   bool
		expectedPayload string
	}{
		{"below threshold stays plain", "short", false, "short"},
		{"above threshold is compressed", long, true, long},
	}

	for _, s := range scenarios {
		t.Run(s.name, func(t *testing.T) {
			rec := runGzipTestHandler(t, GzipConfig{MinLength: 100}, "gzip", func(e *core.RequestEvent) error {
				e.Response.Header().Set("Content-Type", "text/plain")
				_, err := e.Response.Write([]byte(s.body))
				return err
			})

			enc := rec.Header().Get("Content-Encoding")
			if s.expectEncoded {
				if enc != "gzip" {
					t.Fatalf("Expected Content-Encoding gzip, got %q", enc)
				}
				if body := decodeGzipTestBody(t, rec.Body.Bytes()); body != s.expectedPayload {
					t.Fatalf("Expected decompressed body of length %d, got %d", len(s.expectedPayload), len(body))
				}
				return
			}

			if enc != "" {
				t.Fatalf("Expected no Content-Encoding, got %q", enc)
			}
			if body := rec.Body.String(); body != s.expectedPayload {
				t.Fatalf("Expected plain body %q, got %q", s.expectedPayload, body)
			}
		})
	}
}

func TestGzipNoBodyResponse(t *testing.T) {
	t.Parallel()

	rec := runGzipTestHandler(t, GzipConfig{}, "gzip", func(e *core.RequestEvent) error {
		return e.NoContent(http.StatusNoContent)
	})

	if rec.Code != http.StatusNoContent {
		t.Fatalf("Expected status 204, got %d", rec.Code)
	}
	if enc := rec.Header().Get("Content-Encoding"); enc != "" {
		t.Fatalf("Expected no Content-Encoding for empty body, got %q", enc)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("Expected empty body, got %q", rec.Body.String())
	}
}
