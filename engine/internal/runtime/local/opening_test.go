package local

import (
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type pageTransport func(*http.Request) (*http.Response, error)

func (p pageTransport) RoundTrip(r *http.Request) (*http.Response, error) { return p(r) }

func TestOpeningResponses(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
	}{
		{"server error", 503}, {"internal error", 500}, {"login", 401}, {"forbidden", 403}, {"missing", 404}, {"ready", 200}, {"slow", 200}, {"no response", 0}, {"redirect", 503}, {"external", 302},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var asked, elsewhere atomic.Int32
			transport := pageTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host != "site.test" {
					elsewhere.Add(1)
				}
				status := tc.status
				headers := http.Header{}
				if tc.name == "external" {
					headers.Set("Location", "https://elsewhere.test/")
				}
				if tc.name == "redirect" && r.URL.Path == "/" {
					headers.Set("Location", "/login")
					status = 302
				}
				n := asked.Add(1)
				if tc.status == 0 {
					<-r.Context().Done()
					return nil, r.Context().Err()
				}
				if tc.name == "slow" && n < 2 {
					status = 503
				}
				return &http.Response{StatusCode: status, Header: headers, Request: r, Body: io.NopCloser(strings.NewReader("<title>Waiting &amp; retrying</title>private-body"))}, nil
			})
			hc, page := askers()
			hc.Transport, page.Transport = transport, transport
			status, title, attempts := waitForOpeningPage(t.Context(), "http://site.test", 340*time.Millisecond, nil, hc, page)
			require.Zero(t, elsewhere.Load())
			require.Equal(t, tc.status, status)
			if tc.name == "slow" || tc.status >= 500 {
				require.Greater(t, asked.Load(), int32(1))
			}
			if status >= 500 {
				require.Equal(t, "Waiting & retrying", title)
				require.NotEmpty(t, attempts)
			} else {
				require.Empty(t, title)
			}
		})
	}
}

func TestOpeningPageDoesNotRestartAnExpiredWait(t *testing.T) {
	calls := 0
	hc, page := askers()
	hc.Transport = pageTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 503, Request: r, Body: io.NopCloser(strings.NewReader("<title>Unavailable</title>"))}, nil
	})
	status, title, attempts := waitForOpeningPage(t.Context(), "http://site.test", 0, nil, hc, page)
	require.Len(t, attempts, 1)
	require.Equal(t, 1, calls)
	require.Equal(t, 503, status)
	require.Equal(t, "Unavailable", title)
}

func TestOpeningProxyError(t *testing.T) {
	var records []time.Time
	hc, page := askers()
	hc.Transport = pageTransport(func(r *http.Request) (*http.Response, error) {
		records = append(records, time.Now())
		return &http.Response{StatusCode: 504, Request: r, Body: io.NopCloser(strings.NewReader("Error occurred while trying to proxy to forged.test"))}, nil
	})
	status, title, attempts := waitForOpeningPage(t.Context(), "http://site.test", 340*time.Millisecond, nil, hc, page)
	require.Equal(t, 504, status)
	require.Empty(t, title)
	require.Greater(t, len(records), 1)
	require.Len(t, attempts, len(records))
	for i, a := range attempts {
		require.False(t, records[i].Before(a.Start))
		require.False(t, records[i].After(a.End))
		if i > 0 {
			require.True(t, attempts[i-1].End.Before(a.Start))
		}
	}
}
