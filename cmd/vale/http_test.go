package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func shortStall(t *testing.T) {
	t.Helper()
	old := stallTimeout
	stallTimeout = 100 * time.Millisecond
	t.Cleanup(func() { stallTimeout = old })
}

// A server that never answers, and one that stops partway through the
// body, both end the download instead of hanging it.
func TestDownloadGivesUpOnStalledServer(t *testing.T) {
	shortStall(t)

	for name, partial := range map[string]bool{"no response": false, "partial body": true} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if partial {
					_, _ = w.Write([]byte("PK"))
					w.(http.Flusher).Flush()
				}
				<-r.Context().Done()
			}))
			defer srv.Close()

			done := make(chan error, 1)
			go func() {
				_, err := fetchPinned(srv.URL+"/Style.zip", t.TempDir(), "")
				done <- err
			}()

			select {
			case err := <-done:
				if err == nil || !strings.Contains(err.Error(), "stopped responding") {
					t.Fatalf("expected a stall error, got %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the download hung on a stalled server")
			}
		})
	}
}

// A server slower than the timeout overall, but never silent for that long,
// is not a stall.
func TestDownloadAllowsSlowServer(t *testing.T) {
	shortStall(t)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for range 6 {
			_, _ = w.Write([]byte("x"))
			w.(http.Flusher).Flush()
			time.Sleep(40 * time.Millisecond)
		}
	}))
	defer srv.Close()

	b, err := fetchJSON(srv.URL)
	if err != nil || string(b) != "xxxxxx" {
		t.Fatalf("expected the whole body, got %q (%v)", b, err)
	}
}

func TestSyncReportsUnreachableLibrary(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	quickRetry(t)
	old := library
	library = srv.URL
	t.Cleanup(func() { library = old })

	_, err := syncPkg("Microsoft", t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "could not look up 'Microsoft' in the package library") {
		t.Fatalf("expected the library to be named as the failure, got %v", err)
	}
	if strings.Contains(err.Error(), "not a valid URL") {
		t.Fatalf("the name was blamed for a network failure: %v", err)
	}
}

func quickRetry(t *testing.T) {
	t.Helper()
	old := getBackoff
	getBackoff = time.Millisecond
	t.Cleanup(func() { getBackoff = old })
}

// A nonstandard status, like GitHub's 618 for an expired redirect, is
// retried; the next answer is used.
func TestDownloadRetriesNonstandardStatus(t *testing.T) {
	quickRetry(t)

	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		if hits == 1 {
			w.WriteHeader(618)
			_, _ = w.Write([]byte("jwt:expired"))
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	b, err := fetchJSON(srv.URL)
	if err != nil || string(b) != "ok" || hits != 2 {
		t.Fatalf("expected success on the second try, got %q (%v) after %d hits", b, err, hits)
	}
}

func TestDownloadGivesUpOnRepeatedNonstandardStatus(t *testing.T) {
	quickRetry(t)

	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.WriteHeader(618)
	}))
	defer srv.Close()

	_, err := fetchPinned(srv.URL+"/Style.zip", t.TempDir(), "")
	if err == nil || !strings.Contains(err.Error(), "618") {
		t.Fatalf("expected a 618 error, got %v", err)
	}
	if hits != getAttempts {
		t.Fatalf("expected %d attempts, got %d", getAttempts, hits)
	}
}

// A server's own error, or a request to slow down, is worth another try;
// an answer that would be the same again is not.
func TestDownloadRetriesOnlyWhatMayChange(t *testing.T) {
	quickRetry(t)

	for status, want := range map[int]int{
		http.StatusServiceUnavailable: getAttempts,
		http.StatusBadGateway:         getAttempts,
		http.StatusTooManyRequests:    getAttempts,
		http.StatusNotFound:           1,
		http.StatusForbidden:          1,
	} {
		hits := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits++
			w.WriteHeader(status)
		}))
		if _, err := fetchJSON(srv.URL); err == nil || hits != want {
			t.Errorf("%d: got %d attempts (%v), want %d", status, hits, err, want)
		}
		srv.Close()
	}
}

func TestDownloadRetriesADroppedConnection(t *testing.T) {
	quickRetry(t)

	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		if hits == 1 {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				conn.Close()
			}
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	if b, err := fetchJSON(srv.URL); err != nil || string(b) != "ok" {
		t.Fatalf("got %q (%v), want the second answer", b, err)
	}
}

// Only a server that went quiet is said to have stopped responding.
func TestDownloadNamesWhatFailed(t *testing.T) {
	quickRetry(t)

	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()

	_, err := fetchJSON(url)
	if err == nil || strings.Contains(err.Error(), "stopped responding") {
		t.Fatalf("got %v, want the connection's own error", err)
	}
}

func TestDownloadStopsAtItsSizeLimit(t *testing.T) {
	oldArchive, oldJSON := maxDownload, maxJSON
	maxDownload, maxJSON = 8, 8
	t.Cleanup(func() { maxDownload, maxJSON = oldArchive, oldJSON })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", 64)))
	}))
	defer srv.Close()

	if _, err := fetchJSON(srv.URL); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("fetchJSON: got %v", err)
	}
	if _, err := fetchPinned(srv.URL+"/Style.zip", t.TempDir(), ""); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("fetchPinned: got %v", err)
	}
}

func TestLibraryIsReadOncePerRun(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		_, _ = w.Write([]byte(`[{"name": "A", "url": "https://example.com/A.zip"}]`))
	}))
	defer srv.Close()

	old := library
	library = srv.URL
	t.Cleanup(func() { library = old; delete(libraries, srv.URL) })

	for range 3 {
		if url, err := inLibrary("A", ""); err != nil || url != "https://example.com/A.zip" {
			t.Fatalf("got %q (%v)", url, err)
		}
	}
	if hits != 1 {
		t.Errorf("the library was fetched %d times", hits)
	}
}
