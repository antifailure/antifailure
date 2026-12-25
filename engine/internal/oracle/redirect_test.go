package oracle

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

// Both versions send a visitor to a login page somewhere else. The page is
// never asked, the two are equal, and another page is a difference.
func TestSend_ARedirectOffTheApplicationIsTheAnswer(t *testing.T) {
	var elsewhere atomic.Int32
	login := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) }))
	defer login.Close()
	version := func(page, state string) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/account":
				http.Redirect(w, r, login.URL+page+"?state="+state+"&redirect_uri=http://"+r.Host+"/back", http.StatusFound)
			case "/old":
				http.Redirect(w, r, "/new", http.StatusFound)
			case "/loop":
				http.Redirect(w, r, "http://"+r.Host+"/loop", http.StatusFound)
			case "/new":
				_, _ = w.Write([]byte("here"))
			}
		}))
		t.Cleanup(srv.Close)
		return srv.URL
	}
	base, same, moved := version("/login", "a1"), version("/login", "b2"), version("/signin", "c3")
	send := func(url, path string) Response {
		got := (&Driver{}).Send(context.Background(), url, Probe{Path: path})
		require.Empty(t, got.Err)
		return got
	}

	was := send(base, "/account")
	require.Equal(t, http.StatusFound, was.Status)
	require.Equal(t, login.URL+"/login?redirect_uri=&state=", was.Headers.Get("Location"))
	require.Equal(t, was.Headers.Get("Location"), send(same, "/account").Headers.Get("Location"))
	require.NotEqual(t, was.Headers.Get("Location"), send(moved, "/account").Headers.Get("Location"))
	require.Zero(t, elsewhere.Load(), "another server was asked")

	require.Equal(t, "here", string(send(base, "/old").Body), "a redirect inside the application is followed")
	require.Equal(t, "/loop", send(base, "/loop").Headers.Get("Location"), "a loop ends")
}

func TestLeadsTo(t *testing.T) {
	const base = "http://127.0.0.1:46001"
	for location, want := range map[string]string{
		"/a?b=1&a=2":                       "/a?a=&b=",
		"next":                             "next",
		base + "/a":                        "/a",
		"https://127.0.0.1:46001/a":        "https://this application/a",
		"https://u:p@id.example/a?x=1#t=2": "https://id.example/a?x=",
		"//cdn.example/a":                  "//cdn.example/a",
		"https://id.example/%zz":           unreadable,
		"javascript:alert(1)":              unreadable,
		"mailto:someone@example.test":      unreadable,
	} {
		require.Equal(t, want, leadsTo(base, location), location)
	}
}

// The whole comparison, with one value planted wherever an address can hold one.
// The finding says that the address changed and never holds the value.
func TestCompare_NoFindingHoldsAValueFromAnAddress(t *testing.T) {
	const token = "tok3nplanted"
	for name, location := range map[string]string{
		"a user and password":         "https://" + token + ":" + token + "@id.example/in",
		"a parameter":                 "https://id.example/in?code=" + token,
		"after the hash":              "https://id.example/in#access_token=" + token,
		"after the hash, encoded":     "https://id.example/in#a%2Fb=" + token,
		"an address of its own":       "/in?code=" + token + "#" + token,
		"an address without a scheme": "//" + token + "@id.example/in?code=" + token,
		"an address nobody can read":  "https://id.example/%zz?code=" + token,
		"an address that is a script": "javascript:" + token,
	} {
		for _, status := range []int{http.StatusFound, http.StatusCreated} {
			answer := func(to string) string {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/in" {
						// The page the redirect inside the application leads to
						// ends without an answer.
						panic(http.ErrAbortHandler)
					}
					w.Header().Set("Location", to)
					w.WriteHeader(status)
				}))
				t.Cleanup(srv.Close)
				return srv.URL
			}
			probes := Drive(context.Background(), &Driver{}, answer("https://id.example/before"), answer(location),
				[]Probe{{Name: "go", Path: "/go"}}, nil)
			result := Compare(Input{Probes: probes})
			require.NotEmpty(t, result.Findings, "%s, %d", name, status)
			out, err := json.Marshal(result)
			require.NoError(t, err)
			require.False(t, strings.Contains(string(out), token), "%s, %d: %s", name, status, out)
		}
	}
}

// Go and Express write the address of a redirect into its body, so a value made
// for one visit made two equal versions differ on every run.
func TestCompare_TheBodyOfARedirectIsNotCompared(t *testing.T) {
	compare := func(base, cand Response) []Finding {
		return Compare(Input{Probes: []ProbeResult{{Name: "go", Baseline: base, Candidate: cand}}}).Findings
	}
	answer := func(status int, location, body string) Response {
		h := http.Header{}
		if location != "" {
			h.Set("Location", location)
		}
		return Response{Status: status, Headers: h, Body: []byte(body), Bytes: len(body), ContentType: "text/html"}
	}
	require.Empty(t, compare(answer(302, "/in?state=", "to /in?state=a1"), answer(302, "/in?state=", "to /in?state=b2")))
	require.NotEmpty(t, compare(answer(302, "/in", "x"), answer(302, "/out", "x")), "another address is a difference")
	require.NotEmpty(t, compare(answer(200, "/in", "one"), answer(200, "/in", "two")), "any other answer is compared")
	require.NotEmpty(t, compare(answer(300, "", "one"), answer(300, "", "two")), "without an address the body is all there is")

	one := compare(answer(200, "", "same"), answer(302, "/in", "to /in?code=tok3nplanted"))
	require.Len(t, one, 2, "the status and the address, and not the body")
}

func TestCompare_NoHeaderPrintsAValue(t *testing.T) {
	const token = "tok3nplanted"
	for header, tc := range map[string]struct{ value, says string }{
		"Refresh":           {"0; url=https://id.example/in?code=" + token, "https://id.example/in?code="},
		"Content-Location":  {"/in?code=" + token, "/in?code="},
		"Link":              {`<https://id.example/a?code=` + token + `>; rel="` + token + `", </b>; rel=next`, "https://id.example/a?code=, /b"},
		"HX-Redirect":       {"/in#" + token, `"/in"`},
		"X-Nextjs-Redirect": {"/in?code=" + token, "/in?code="},
		"Location":          {"/in?code=" + token, "/in?code="},
		"X-Session":         {token, "the value changed"},
		"Hx-Location":       {`{"path":"/in?code=` + token + `"}`, "the value changed"},
	} {
		serve := func(value string) string {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if value != "" {
					w.Header().Set(header, value)
				}
			}))
			t.Cleanup(srv.Close)
			return srv.URL
		}
		found := func(base, cand string) string {
			probes := Drive(context.Background(), &Driver{}, serve(base), serve(cand), []Probe{{Name: "go", Path: "/go"}}, nil)
			result := Compare(Input{Probes: probes})
			require.Len(t, result.Findings, 1, header)
			var out strings.Builder
			enc := json.NewEncoder(&out)
			enc.SetEscapeHTML(false)
			require.NoError(t, enc.Encode(result.Findings))
			require.NotContains(t, out.String(), token, header)
			return out.String()
		}
		require.Contains(t, found("/before", tc.value), tc.says, header)
		found("", tc.value)
		found(tc.value, "")
	}
}
