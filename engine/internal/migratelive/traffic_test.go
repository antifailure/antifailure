package migratelive

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestTheTrafficGoesOnWhileAPageIsStuck(t *testing.T) {
	stuck := make(chan struct{})
	var asked atomic.Int32
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		require.Equal(t, http.MethodGet, q.Method)
		require.Equal(t, "1", q.Header.Get("X-Antifailure-Load"))
		if q.URL.Path == "/stuck" {
			asked.Add(1)
			<-stuck
		}
	}))
	defer app.Close()
	free := sync.OnceFunc(func() { close(stuck) })
	defer free() // also when the test fails, or closing the server would wait for ever
	traffic := Start(t.Context(), app.URL, []string{"/stuck", "/free"})
	require.Eventually(t, func() bool { return asked.Load() >= 3 }, 5*time.Second, 10*time.Millisecond, "it waited for an answer")
	free()
	count := map[string]int{}
	for _, a := range traffic.Stop() {
		require.Equal(t, 200, a.Status)
		count[a.Page]++
	}
	// Every request that was sent is in the result, also the ones that were stuck.
	require.EqualValues(t, asked.Load(), count["/stuck"])
	require.Positive(t, count["/free"])
}

func TestTheTrafficEndsWithTheRun(t *testing.T) {
	app := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, q *http.Request) { <-q.Context().Done() }))
	defer app.Close()
	ctx, cancel := context.WithCancel(t.Context())
	traffic := Start(ctx, app.URL, []string{"/"})
	time.Sleep(50 * time.Millisecond)
	cancel()
	began := time.Now()
	require.Empty(t, traffic.Stop(), "a request that we ended is no answer of the application")
	require.Less(t, time.Since(began), 5*time.Second)
}

func TestOnlyPagesThatAVisitorSeesAreKept(t *testing.T) {
	outside := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("the traffic left the application")
	}))
	defer outside.Close()
	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("/login", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("/account", func(w http.ResponseWriter, q *http.Request) {
		http.Redirect(w, q, "/login?token=s3cret", http.StatusFound)
	})
	mux.HandleFunc("/away", func(w http.ResponseWriter, q *http.Request) { http.Redirect(w, q, outside.URL, http.StatusFound) })
	mux.HandleFunc("/broken", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "secret row", http.StatusInternalServerError)
	})
	app := httptest.NewServer(mux)
	defer app.Close()

	keep, left, names := Choose(t.Context(), app.URL, []string{"/ok", "/account", "/away", "/broken", "/ok"}, open)
	require.Empty(t, names)
	require.Equal(t, []string{"/ok", "/login"}, keep)
	require.Equal(t, []Page{
		{Path: "/account", Status: 302, Why: "it sends visitors on to /login"},
		{Path: "/away", Status: 302, Why: "it answers 302 to a visitor who is not signed in"},
		{Path: "/broken", Status: 500, Why: "it answers 500 to a visitor who is not signed in"},
	}, left)
}

func open(string) bool { return false }

// An address that the application made can hold a token, in its path too.
func TestOnlyTheFirstPartOfARedirectIsPrinted(t *testing.T) {
	const token = "eyJhbGciOiJIUzI1NiJ9.token"
	var signedOut atomic.Bool
	mux := http.NewServeMux()
	for from, to := range map[string]string{
		"/start": "/s/" + token + "/home", "/cart": "/" + token, "/a": "/users/sign_in", "/b": "/users/sign_up",
		"/bad": "/x/" + token + "/bad", "/leave": "/logout",
	} {
		mux.HandleFunc(from, func(w http.ResponseWriter, q *http.Request) { http.Redirect(w, q, to, http.StatusFound) })
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, q *http.Request) {
		if strings.HasSuffix(q.URL.Path, "/bad") {
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	mux.HandleFunc("/logout", func(http.ResponseWriter, *http.Request) { signedOut.Store(true) })
	app := httptest.NewServer(mux)
	defer app.Close()

	keep, left, names := Choose(t.Context(), app.URL, []string{"/start", "/cart", "/a", "/b", "/bad", "/leave"},
		func(page string) bool { return page == "/logout" })
	require.Equal(t, []string{"/s/" + token + "/home", "/" + token, "/users/sign_in", "/users/sign_up"}, keep, "they are still opened")
	require.NotContains(t, fmt.Sprintf("%+v", left), "token")
	require.False(t, signedOut.Load(), "unsafe_routes counts behind a redirect too")

	m := Measured{Pages: keep}
	for _, p := range keep {
		m.Answers = append(m.Answers, Answer{Page: p})
	}
	m.Rename(names)
	require.Equal(t, []string{"/s/…", "the page behind /cart", "/users/…", "/users/… (2)"}, m.Pages)
	for i, a := range m.Answers {
		require.Equal(t, m.Pages[i], a.Page)
	}
}

func TestUsable(t *testing.T) {
	for route, want := range map[string]string{
		"/orders": "/orders", "GET /orders?page=2": "/orders?page=2", " / ": "/",
		"POST /orders": "", "orders": "", "//example.com/x": "", "/orders/{id}": "", "/a/*": "", "http://example.com/": "", "/a#b": "",
	} {
		got, why := Usable(route)
		require.Equal(t, want, got, route)
		require.Equal(t, want == "", why != "", route)
	}
}
