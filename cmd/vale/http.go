package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// stallTimeout is how long a download may go without a response, or without
// another byte of one, before it's given up on. It bounds silence, not the
// whole transfer, so a large model on a slow line still finishes.
var stallTimeout = 30 * time.Second

// getAttempts and getBackoff bound retries of an answer that may not come
// twice: a connection that fails, a server's own error, a request to slow
// down, or a nonstandard status, such as the 618 GitHub's CDN sends for an
// expired release redirect.
var (
	getAttempts = 3
	getBackoff  = 500 * time.Millisecond
)

// httpGet is http.Get that gives up on a server that stops answering, and
// asks again for an answer worth a second try.
func httpGet(url string) (*http.Response, error) {
	for attempt := 1; ; attempt++ {
		resp, err := getOnce(url)
		if attempt == getAttempts || !retryable(resp, err) {
			return resp, err
		}
		if resp != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
			resp.Body.Close()
		}
		time.Sleep(time.Duration(attempt) * getBackoff)
	}
}

func retryable(resp *http.Response, err error) bool {
	if err != nil {
		// A server that went quiet has had its time, and a URL that
		// can't be asked for fails the same way each time.
		var stall stallError
		return !errors.As(err, &stall) && !strings.Contains(err.Error(), "unsupported protocol scheme")
	}
	code := resp.StatusCode
	return code < 100 || code >= 500 || code == http.StatusTooManyRequests || code == http.StatusRequestTimeout
}

// maxDownload bounds an archive, and maxJSON a response read into memory.
var (
	maxDownload int64 = 2 << 30
	maxJSON     int64 = 32 << 20
)

// readBody reads at most limit bytes of body into w, and reports one
// that is longer.
func readBody(w io.Writer, body io.Reader, limit int64, url string) error {
	n, err := io.Copy(w, io.LimitReader(body, limit+1))
	if err == nil && n > limit {
		err = fmt.Errorf("'%s' is larger than %d MiB", url, limit>>20)
	}
	return err
}

func getOnce(url string) (*http.Response, error) {
	ctx, cancel := context.WithCancel(context.Background())
	timer := time.AfterFunc(stallTimeout, cancel)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		timer.Stop()
		cancel()
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		// Asked before the cancel below, which would make every failure
		// look like a server that went quiet.
		quiet := ctx.Err() != nil
		timer.Stop()
		cancel()
		if quiet {
			err = stalled(url)
		}
		return nil, err
	}
	resp.Body = &stallReader{body: resp.Body, url: url, ctx: ctx, timer: timer, cancel: cancel}
	return resp, nil
}

type stallError string

func (e stallError) Error() string { return string(e) }

func stalled(url string) error {
	return stallError("'" + url + "' stopped responding for " + stallTimeout.String())
}

// stallReader restarts the timer on every read that returns.
type stallReader struct {
	body   io.ReadCloser
	url    string
	ctx    context.Context //nolint:containedctx // lives as long as the body
	timer  *time.Timer
	cancel context.CancelFunc
}

func (r *stallReader) Read(p []byte) (int, error) {
	n, err := r.body.Read(p)
	if err != nil && err != io.EOF && r.ctx.Err() != nil {
		return n, stalled(r.url)
	}
	r.timer.Reset(stallTimeout)
	return n, err
}

func (r *stallReader) Close() error {
	r.timer.Stop()
	r.cancel()
	return r.body.Close()
}
