package injection

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/security"
)

func only(class report.PolicyKey) report.Policy {
	return report.Policy{Security: map[report.PolicyKey]report.Level{class: report.LevelFail}}
}

// A real shell runs the command, for the reason postgres_test.go gives.
func TestShell_AnUnsafeCommandIsFoundInEveryPlace(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("this machine has no sh")
	}
	commands := map[string]string{
		"bare":                       "echo @",
		"bare, with more behind it":  "echo @ out.png",
		"double quotes":              `echo "file: @"`,
		"single quotes":              "echo 'file: @' out.png",
		"after a command that fails": "false && echo @; echo '@'",
	}
	mux := http.NewServeMux()
	var routes []security.Route
	names := map[string]string{}
	for name, command := range commands {
		for _, safe := range []bool{false, true} {
			path := fmt.Sprintf("/%d", len(routes))
			names[path] = fmt.Sprintf("%s, safe %v", name, safe)
			routes = append(routes, security.Route{Method: http.MethodGet, Path: path, Params: []string{"q"}})
			mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
				value := r.URL.Query().Get("q")
				cmd := exec.Command("sh", "-c", strings.ReplaceAll(command, "@", value))
				if safe {
					cmd = exec.Command("sh", "-c", `echo "$1"`, "sh", value)
				}
				out, _ := cmd.CombinedOutput()
				_, _ = w.Write(out)
			})
		}
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()
	// The product's own sleep. Each answer starts a program, which takes a tenth of
	// a second or more on a busy Windows machine, and a shorter sleep leaves less
	// room for that than the product does.
	sleep := New().(*family).sleep
	got, unjudged := foundWithSleep(t, srv.URL, routes, only(RuleCommand), sleep)
	for path, name := range names {
		_, ok := got[path]
		require.Equal(t, strings.HasSuffix(name, "safe false"), ok, "%s (named as not tested: %v)", name, unjudged[path])
	}
}

// A page whose shell runs what stands outside single quotes, so one of the two values
// that the prober sends. at says how long a request with that one takes, by its
// number, for the sleep that it was asked for. A key is a path, which is asked with GET,
// or a method and a path.
func shellPage(t *testing.T, seen *[]string, at map[string]func(n int, asked time.Duration) time.Duration) (string, []security.Route) {
	t.Helper()
	var mu sync.Mutex
	asked := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		value := r.URL.Query().Get("q")
		if strings.Contains(value, "'") {
			return
		}
		_, rest, _ := strings.Cut(value, "$(sleep ")
		seconds, _, _ := strings.Cut(rest, ")")
		d, err := strconv.ParseFloat(seconds, 64)
		if err != nil {
			t.Errorf("no sleep in %q", r.URL.RawQuery)
		}
		page := r.URL.Path
		if r.Method != http.MethodGet {
			page = r.Method + " " + page
		}
		mu.Lock()
		asked[page]++
		n := asked[page]
		*seen = append(*seen, page)
		mu.Unlock()
		time.Sleep(at[page](n, time.Duration(d*float64(time.Second))))
	}))
	t.Cleanup(srv.Close)
	var routes []security.Route
	for _, page := range slices.Sorted(maps.Keys(at)) {
		method, path, ok := strings.Cut(page, " ")
		if !ok {
			method, path = http.MethodGet, page
		}
		routes = append(routes, security.Route{Method: method, Path: path, Params: []string{"q"}})
	}
	return srv.URL, routes
}

func TestProbe_APageThatWasUnevenIsLookedAtAgain(t *testing.T) {
	const long = 600 * time.Millisecond
	asTold := func(_ int, d time.Duration) time.Duration { return d }
	quick := func(int, time.Duration) time.Duration { return 0 }
	// The numbered requests take longer than they were told to.
	stallAt := func(late ...int) func(int, time.Duration) time.Duration {
		return func(n int, d time.Duration) time.Duration {
			if slices.Contains(late, n) {
				return d + long
			}
			return d
		}
	}
	// The harmless answers of a proof are the second, the fourth and so on, and one
	// that stalls is asked for again.
	twoStalls := stallAt(4, 5)
	sleptOnce := func(n int, d time.Duration) time.Duration {
		if n > 2 {
			return 0
		}
		return d
	}
	slowAtRest := func(_ int, d time.Duration) time.Duration { return max(d, long) }
	stallsLater := func(n int, d time.Duration) time.Duration {
		if d == 0 && n > 2 {
			return long
		}
		return d
	}
	for name, tc := range map[string]struct {
		at    func(int, time.Duration) time.Duration
		found bool
		named bool
	}{
		"uneven for a moment":                   {twoStalls, true, false},
		"slow for a moment, from the start":     {stallAt(2, 3), true, false},
		"even from the start":                   {asTold, true, false},
		"it slept once and then never again":    {sleptOnce, false, true},
		"uneven in the second look as well":     {stallsLater, false, true},
		"always slow":                           {slowAtRest, false, true},
		"a page that does not run what it gets": {quick, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			var seen []string
			base, routes := shellPage(t, &seen, map[string]func(int, time.Duration) time.Duration{"/a": tc.at, "/b": quick})
			got, err := newTestFamily().Probe(context.Background(), inputWithRoutes(base, routes, only(RuleCommand)))
			if tc.named {
				require.ErrorContains(t, err, `could not test GET /a parameter "q"`)
				require.Regexp(t, `not ruled out\. At GET /a parameter "q" harmless values took \d+(\.\d+)?(ms|µs|s)( to [\d.]+m?s)?, `+
					`values that ask for a sleep of 400ms or 240ms took [\d.]+m?s( to [\d.]+m?s)?$`, err.Error())
				if name == "uneven in the second look as well" {
					require.Regexp(t, `harmless values took [6-9]\d\dms.* took [45]\d\dms`, err.Error(), "each kind has its own times")
				}
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.found, len(got) == 1, "%v", got)
			t.Logf("%d requests to /a", strings.Count(strings.Join(seen, " "), "/a"))
			if !strings.Contains(name, "for a moment") {
				return
			}
			require.Equal(t, "/a", got[0].Where)
			require.Equal(t, "/a", seen[len(seen)-1], "the second look comes after the first look at the other address")
			first := slices.Index(seen, "/b")
			require.Less(t, first, len(seen)-8, "and is a whole proof")
		})
	}
	// Two methods of one address are two pages.
	for name, tc := range map[string]struct {
		proven, other string
		answers       func(int, time.Duration) time.Duration
		provenFirst   bool
	}{
		"GET is proven by its second look, then POST is asked again": {"GET", "POST", twoStalls, true},
		"POST is asked again, then GET is proven by its second look": {"GET", "POST", twoStalls, false},
		"GET is uneven, then POST is proven at once":                 {"POST", "GET", asTold, false},
	} {
		t.Run(name, func(t *testing.T) {
			page := map[string]string{"GET": "/a", "POST": "POST /a"}
			var seen []string
			base, routes := shellPage(t, &seen, map[string]func(int, time.Duration) time.Duration{
				page[tc.proven]: tc.answers, page[tc.other]: stallsLater})
			if (routes[0].Method == tc.proven) != tc.provenFirst {
				slices.Reverse(routes)
			}
			got, err := newTestFamily().Probe(context.Background(), inputWithRoutes(base, routes, only(RuleCommand)))
			require.Len(t, got, 1)
			require.Equal(t, 1, got[0].Count, "one method is proven")
			require.ErrorContains(t, err, "could not test "+tc.other+` /a parameter "q": `)
			require.ErrorContains(t, err, ". At "+tc.other+` /a parameter "q" harmless values took `)
			require.NotContains(t, err.Error(), tc.proven+" /a")
		})
	}
	t.Run("there is no time for a second look", func(t *testing.T) {
		var seen []string
		base, routes := shellPage(t, &seen, map[string]func(int, time.Duration) time.Duration{"/a": twoStalls})
		f := newTestFamily()
		f.lookAgainFor = 0
		got, err := f.Probe(context.Background(), inputWithRoutes(base, routes, only(RuleCommand)))
		require.Empty(t, got)
		require.ErrorContains(t, err, `could not test GET /a parameter "q"`)
	})
	t.Run("the run stops before the second look ends", func(t *testing.T) {
		var seen []string
		ctx, stop := context.WithCancel(context.Background())
		defer stop()
		base, routes := shellPage(t, &seen, map[string]func(int, time.Duration) time.Duration{
			"/a": func(n int, d time.Duration) time.Duration {
				if n == 8 {
					stop()
				}
				return twoStalls(n, d)
			}, "/b": quick})
		got, err := newTestFamily().Probe(ctx, inputWithRoutes(base, routes, only(RuleCommand)))
		require.Empty(t, got)
		require.ErrorContains(t, err, `could not test GET /a parameter "q"`)
	})
}

// A real directory, deeper than most, and a real system file.
func TestTraversal_AFileOutsideTheDirectoryIsFound(t *testing.T) {
	if body, err := os.ReadFile("/etc/passwd"); err != nil || !strings.Contains(string(body), passwdMark) {
		t.Skip("this machine's /etc/passwd does not hold the line the probe looks for")
	}
	dir := filepath.Join(t.TempDir(), "a", "b", "c", "d", "e", "f")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	read := map[string]func(v string) ([]byte, error){
		"/joined":  func(v string) ([]byte, error) { return os.ReadFile(dir + "/" + v) },
		"/decoded": func(v string) ([]byte, error) { d, _ := url.QueryUnescape(v); return os.ReadFile(dir + "/" + d) },
		"/direct":  func(v string) ([]byte, error) { return os.ReadFile(v) },
		"/safe":    func(v string) ([]byte, error) { return os.ReadFile(filepath.Join(dir, filepath.Base(v))) },
	}
	// Each page refuses what another one is for, so that each value has a page
	// that only it can open.
	mux := http.NewServeMux()
	var routes []security.Route
	for path, open := range read {
		routes = append(routes, security.Route{Method: http.MethodGet, Path: path, Params: []string{"q"}})
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			v := r.URL.Query().Get("q")
			if path == "/decoded" && strings.Contains(v, "../") || path == "/direct" && strings.Contains(v, "..") {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			body, err := open(v)
			if err != nil {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write(body)
		})
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()
	got := found(t, srv.URL, routes, only(RulePathTraversal))
	require.Contains(t, got, "/joined")
	require.Contains(t, got, "/decoded")
	require.Contains(t, got, "/direct")
	require.NotContains(t, got, "/safe")
}

// operatorServer reads name[$ne]=x the way common Node.js parsers do, and
// filters like a document database. It is not a real one.
func operatorServer(safe bool) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		rows := []string{"a first item with a name", "a second item with a name"}
		out := []string{}
		for _, row := range rows {
			if !safe && q.Has("q[$ne]") && row != q.Get("q[$ne]") || row == q.Get("q") {
				out = append(out, row)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": out})
	}))
}

func TestNoSQL_AnOperatorInTheParametersNameIsFound(t *testing.T) {
	for _, safe := range []bool{false, true} {
		srv := operatorServer(safe)
		got := found(t, srv.URL, []security.Route{{Method: http.MethodGet, Path: "/items", Params: []string{"q"}}}, only(RuleNoSQL))
		srv.Close()
		require.Equal(t, !safe, len(got) == 1, "safe %v: %v", safe, got)
	}
}

// Each template language is known by how it writes an expression.
func TestTemplate_EachWayToWriteAnExpressionIsTried(t *testing.T) {
	for _, marks := range [][2]string{{"{{", "}}"}, {"${", "}"}, {"<%=", "%>"}, {"#{", "}"}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			v := r.URL.Query().Get("q")
			if rest, ok := strings.CutPrefix(v, marks[0]); ok {
				if inner, ok := strings.CutSuffix(rest, marks[1]); ok && strings.TrimSpace(inner) == tmplExpr {
					v = tmplProduct
				}
			}
			fmt.Fprintf(w, "you said: %s", v)
		}))
		got := found(t, srv.URL, []security.Route{{Method: http.MethodGet, Path: "/", Params: []string{"q"}}}, only(RuleTemplate))
		srv.Close()
		require.Len(t, got, 1, "%s %s", marks[0], marks[1])
	}
}

// The clock of Windows often measures a quick answer as 0. That is an answer.
func TestSlept_AnAnswerThatMeasuresNothingIsAnAnswer(t *testing.T) {
	const sleep = 400 * time.Millisecond
	// The answers in order: a sleeping value, a harmless one, and so on.
	prove := func(last error, took ...time.Duration) error {
		found, _, err := slept(sleep, timeUnits, "")(func(request) (Response, error) {
			if len(took) == 0 {
				return Response{}, last
			}
			next := took[0]
			took = took[1:]
			return Response{Latency: next}, nil
		})
		require.False(t, found)
		require.ErrorIs(t, err, errTooSlow)
		return err
	}
	const asked = "values that ask for a sleep of 400ms or 240ms took "
	require.EqualError(t, prove(nil, sleep, 0, time.Millisecond), "harmless values took 0s, "+asked+"1ms to 400ms")
	// The shortest time stays 0 when a longer one follows it.
	require.EqualError(t, prove(nil, sleep, 0, sleep*3/5, 5*time.Millisecond, time.Millisecond),
		"harmless values took 0s to 5ms, "+asked+"1ms to 400ms")
	// The shorter sleep did not sleep, so nothing is proven.
	require.EqualError(t, prove(nil, sleep, 0, 0), "harmless values took 0s, "+asked+"0s to 400ms")
	require.EqualError(t, prove(errTooSlow, sleep), "no harmless value was answered, "+asked+"400ms")
	// Without one answer there are no times to tell.
	require.Equal(t, errTooSlow, prove(errTooSlow))
}
