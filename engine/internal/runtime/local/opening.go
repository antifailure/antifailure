package local

import (
	"context"
	"io"
	"net/http"
	"time"

	"golang.org/x/net/html"

	"github.com/antifailure/antifailure/engine/pkg/airgap"
)

// Start and health probes share redirect limits. A page cannot send the
// machine running af to any other origin.
func serviceResponse(ctx context.Context, hc, page *http.Client, target string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	resp, err := hc.Do(req)
	if err == nil && airgap.LeadsInside(resp) {
		_ = resp.Body.Close()
		return page.Do(req.Clone(ctx))
	}
	return resp, err
}

// PageAttempt covers one HTTP request including any local redirects.
// The time asleep between retries belongs to no request.
type PageAttempt struct {
	Start, End time.Time
}

// WaitForOpeningPage checks the URL the user opens, even when the service
// has a separate health route. Keep the last answer and the request times.
// An unavailable page has status zero. The caller redacts the title.
func WaitForOpeningPage(ctx context.Context, address string, timeout time.Duration, progress func(string)) (int, string, []PageAttempt) {
	hc, page := askers()
	return waitForOpeningPage(ctx, address, timeout, progress, hc, page)
}

func waitForOpeningPage(ctx context.Context, address string, timeout time.Duration, progress func(string), hc, page *http.Client) (int, string, []PageAttempt) {
	if address == "" {
		return 0, "", nil
	}
	// Even when readiness spent the whole budget, check the final
	// page once with the usual bounded request. Do not start a new wait.
	once := timeout <= 0
	if once {
		timeout = hc.Timeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	wait, lastReport := readyFirstWait, time.Now()
	var status int
	var title string
	var attempts []PageAttempt
	for {
		started := time.Now()
		resp, err := serviceResponse(ctx, hc, page, address)
		if err == nil {
			status = resp.StatusCode
			if status < 500 {
				_ = resp.Body.Close()
				return status, "", nil
			}
			title = openingTitle(resp.Body)
			_ = resp.Body.Close()
		} else if ctx.Err() == nil {
			status, title = 0, ""
		}
		attempts = append(attempts, PageAttempt{Start: started, End: time.Now()})
		if once {
			return status, title, attempts
		}
		if progress != nil && time.Since(lastReport) >= readyReportEvery {
			progress("Still waiting for the opening page.")
			lastReport = time.Now()
		}
		select {
		case <-ctx.Done():
			return status, title, attempts
		case <-time.After(wait):
		}
		wait = nextReadyWait(wait)
	}
}

func openingTitle(body io.Reader) string {
	z := html.NewTokenizer(io.LimitReader(body, 64<<10))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return ""
		case html.StartTagToken:
			name, _ := z.TagName()
			if string(name) == "title" && z.Next() == html.TextToken {
				return string(z.Text())
			}
		}
	}
}
