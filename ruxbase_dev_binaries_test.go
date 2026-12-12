package ruxbase

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestDevPostgresJarSHA256(t *testing.T) {
	t.Parallel()

	for platform, checksum := range devPostgresJarSHA256 {
		if len(checksum) != 64 {
			t.Fatalf("Invalid checksum of %s: %q", platform, checksum)
		}
		if _, err := hex.DecodeString(checksum); err != nil {
			t.Fatalf("Invalid checksum of %s: %v", platform, err)
		}
	}
}

func TestEnsureDevPostgresBinaries(t *testing.T) {
	t.Parallel()

	// a fake binaries jar with a .txz archive
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("postgres-test.txz")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("test archive")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	jar := buf.Bytes()
	sum := sha256.Sum256(jar)
	checksum := hex.EncodeToString(sum[:])

	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if !strings.HasSuffix(r.URL.Path, "/embedded-postgres-binaries-test-x/"+string(devPostgresVersion)+"/"+devPostgresArchiveName("test-x")+".jar") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Write(jar)
	}))
	defer server.Close()

	archivePath := func(dir string) string {
		return filepath.Join(dir, devPostgresArchiveName("test-x")+".txz")
	}

	t.Run("checksum mismatch", func(t *testing.T) {
		dir := t.TempDir()

		err := ensureDevPostgresBinaries(server.URL, dir, "test-x", strings.Repeat("0", 64))
		if err == nil || !strings.Contains(err.Error(), "doesn't match") {
			t.Fatalf("Expected a checksum error, got %v", err)
		}
		if _, err := os.Stat(archivePath(dir)); err == nil {
			t.Fatal("Expected no archive")
		}
	})

	t.Run("missing jar", func(t *testing.T) {
		dir := t.TempDir()

		err := ensureDevPostgresBinaries(server.URL, dir, "other", checksum)
		if err == nil || !strings.Contains(err.Error(), "status 404") {
			t.Fatalf("Expected a download error, got %v", err)
		}
	})

	t.Run("valid jar", func(t *testing.T) {
		dir := t.TempDir()

		if err := ensureDevPostgresBinaries(server.URL, dir, "test-x", checksum); err != nil {
			t.Fatal(err)
		}

		data, err := os.ReadFile(archivePath(dir))
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != "test archive" {
			t.Fatalf("Expected the archive content, got %q", data)
		}

		// the cached archive is not downloaded again
		before := requests.Load()
		if err := ensureDevPostgresBinaries(server.URL, dir, "test-x", checksum); err != nil {
			t.Fatal(err)
		}
		if requests.Load() != before {
			t.Fatal("Expected no download of the cached archive")
		}
	})
}

func TestDevPostgresJarFallback(t *testing.T) {
	t.Parallel()

	var fallbackCalls atomic.Int32
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fallbackCalls.Add(1)
		_, _ = w.Write([]byte("archive"))
	}))
	defer fallback.Close()

	for _, status := range []int{http.StatusTooManyRequests, http.StatusServiceUnavailable, http.StatusNotFound} {
		primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
		}))
		before := fallbackCalls.Load()
		resp, err := fetchDevPostgresJar(primary.Client(), []string{primary.URL, fallback.URL})
		primary.Close()
		if status == http.StatusNotFound {
			if err == nil || fallbackCalls.Load() != before {
				t.Fatal("permanent error must not trigger fallback")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || fallbackCalls.Load() != before+1 {
			t.Fatal("transient failure did not reach the alternate endpoint")
		}
	}
}

func TestDevPostgresJarRetriesWhileEveryEndpointIsRateLimited(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// the first two rounds (two endpoints each) are rate limited
		if calls.Add(1) <= 4 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte("archive"))
	}))
	defer server.Close()

	resp, err := fetchDevPostgresJarWithRetry(server.Client(), []string{server.URL, server.URL}, 3, 0)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if calls.Load() != 5 {
		t.Fatalf("Expected 5 requests, got %d", calls.Load())
	}
}

func TestDevPostgresJarRetryIsBoundedAndSkipsPermanentErrors(t *testing.T) {
	t.Parallel()

	for status, wantCalls := range map[int]int32{http.StatusTooManyRequests: 6, http.StatusNotFound: 1} {
		var calls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.WriteHeader(status)
		}))
		resp, err := fetchDevPostgresJarWithRetry(server.Client(), []string{server.URL, server.URL}, 3, 0)
		server.Close()
		if err == nil || resp != nil {
			t.Fatalf("status %d: expected an error", status)
		}
		if calls.Load() != wantCalls {
			t.Fatalf("status %d: expected %d requests, got %d", status, wantCalls, calls.Load())
		}
	}
}
