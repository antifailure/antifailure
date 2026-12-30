package injection

import (
	"context"
	"fmt"
	"hash/fnv"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/security"
)

// allFail is a policy that fails on every injection key, so a proven vector
// becomes a fail finding.
func allFail() report.Policy {
	m := map[report.PolicyKey]report.Level{}
	for _, k := range keys() {
		m[k.Key] = report.LevelFail
	}
	return report.Policy{Security: m}
}

// Pure oracle unit tests: fast, deterministic, mutation targets.

func TestAssessTemplate(t *testing.T) {
	control := Response{Body: "you said: af_control"}
	evaluated := Response{Body: "result: " + tmplProduct}
	ok, effect := assessTemplate(control, evaluated)
	require.True(t, ok)
	require.NotEmpty(t, effect)

	// A reflected expression that did not evaluate is not a finding.
	reflected := Response{Body: "you said: " + tmplExpr}
	ok, _ = assessTemplate(control, reflected)
	require.False(t, ok, "a reflected expression is not an evaluated one")

	// Some template languages group the digits of a number.
	for _, body := range []string{"67,239,919", "67.239.919", "67 239 919", "67\u00a0239\u00a0919"} {
		ok, _ = assessTemplate(control, Response{Body: body})
		require.True(t, ok, body)
	}

	// A control that already carries the product cannot prove anything.
	ok, _ = assessTemplate(Response{Body: tmplProduct}, Response{Body: tmplProduct})
	require.False(t, ok)

	// The product AND the raw expression both present is reflection, not
	// evaluation: the expression survived, so the engine did not render it.
	ok, _ = assessTemplate(control, Response{Body: tmplProduct + " from " + tmplExpr})
	require.False(t, ok, "the expression surviving alongside the product is reflection")
}

func TestAssessTraversal(t *testing.T) {
	ok, effect := assessTraversal(Response{Body: "you said: af_control"}, Response{Body: "root:x:0:0:root:/root"})
	require.True(t, ok)
	require.NotEmpty(t, effect)
	// The path being echoed back is not the file being read.
	ok, _ = assessTraversal(Response{Body: "af_control"}, Response{Body: "../../../etc/passwd not found"})
	require.False(t, ok, "an echoed path is not a leaked file")

	// A page that always shows passwd like content proves nothing: the control
	// already carries the mark, so the payload changed nothing.
	ok, _ = assessTraversal(Response{Body: "root:x:0:0"}, Response{Body: "root:x:0:0"})
	require.False(t, ok, "the mark present in the control proves nothing")
}

func TestHasSQLError(t *testing.T) {
	require.True(t, hasSQLError("ERROR: syntax error at or near \"'\""))
	require.True(t, hasSQLError("psycopg2.errors.SyntaxError"))
	require.True(t, hasSQLError(`ERROR: unterminated quoted identifier at or near """`))
	require.True(t, hasSQLError("SQLSTATE[42601]: Syntax error"))
	require.False(t, hasSQLError("you said: af_control"))
	// The database was given these values correctly and did not like them.
	require.False(t, hasSQLError(`invalid input syntax for type integer: "af_control" (SQLSTATE 22P02)`))
	require.False(t, hasSQLError(`syntax error in tsquery: "af_control" (SQLSTATE 42601)`))
	require.False(t, hasSQLError(`syntax error at or near """ of jsonpath input (SQLSTATE 42601)`))
}

// timedPage answers a payload of slept with a latency made from the seconds the
// payload asks for, and counts the requests.
func timedPage(t *testing.T, latency func(n int, asked time.Duration) time.Duration) (asker, *int) {
	n := 0
	return func(r request) (Response, error) {
		seconds, err := strconv.ParseFloat(r.value, 64)
		require.NoError(t, err)
		n++
		return Response{Status: http.StatusOK, Latency: latency(n, time.Duration(seconds*float64(time.Second)))}, nil
	}, &n
}

// A page that nobody could judge is named, and never passes as clean.
func TestProbe_APageTooSlowToJudgeIsNamed(t *testing.T) {
	for name, tc := range map[string]struct {
		wait time.Duration
		cut  bool
		said bool
	}{
		"always slow":  {wait: 130 * time.Millisecond, said: true},
		"no answer":    {cut: true, said: true},
		"a quick page": {},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				if tc.cut {
					panic(http.ErrAbortHandler)
				}
				time.Sleep(tc.wait)
			}))
			defer srv.Close()
			f := newTestFamily()
			if tc.said {
				f.sleep = 100 * time.Millisecond
			}
			got, err := f.Probe(context.Background(),
				inputWithRoutes(srv.URL, []security.Route{{Path: "/slow", Params: []string{"q"}}}, allFail()))
			require.Empty(t, got)
			if !tc.said {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, `could not test GET /slow parameter "q"`)
		})
	}
}

func TestSlept(t *testing.T) {
	const ms = time.Millisecond
	// lateAt sleeps as told, and one second longer at one request. The fifth is a
	// sleep of the first length and the seventh one of the second.
	lateAt := func(late int) func(int, time.Duration) time.Duration {
		return func(n int, d time.Duration) time.Duration {
			if n == late {
				return d + 1000*ms
			}
			return d
		}
	}
	// stallAt sleeps as told, and answers the numbered requests after nine seconds.
	stallAt := func(slow ...int) func(int, time.Duration) time.Duration {
		return func(n int, d time.Duration) time.Duration {
			if slices.Contains(slow, n) {
				return 9000 * ms
			}
			return d
		}
	}
	// cutOff sleeps so many times as long as told, and never longer than the limit
	// of the page or its database.
	cutOff := func(times, limit int) func(int, time.Duration) time.Duration {
		return func(_ int, d time.Duration) time.Duration {
			return min(d*time.Duration(times), time.Duration(limit)*ms)
		}
	}
	// inOrder answers each request with its own time, in milliseconds.
	inOrder := func(times ...int) func(int, time.Duration) time.Duration {
		return func(n int, _ time.Duration) time.Duration { return time.Duration(times[min(n, len(times))-1]) * ms }
	}
	// These slept or were slow at first, and are not called clean.
	tooSlowToTell := []string{
		"a second sleep that is none", "two harmless answers stall", "it stalls when asked again",
		"a page that is always slow", "a quick page that turned slow", "slower at rest than asleep",
		"a page slow for one request", "a page slow on every other", "a page that slept once only",
		"both sleeps are cut off", "a page uneven by a second",
		"cut off below the first sleep", "an answer just too early",
	}
	for name, tc := range map[string]struct {
		latency func(n int, asked time.Duration) time.Duration
		want    bool
		asked   int
	}{
		"a page that sleeps":            {func(_ int, d time.Duration) time.Duration { return d + 20*ms }, true, 8},
		"a page that sleeps twice":      {func(_ int, d time.Duration) time.Duration { return 2*d + 20*ms }, true, 8},
		"a slow page that sleeps":       {func(_ int, d time.Duration) time.Duration { return d + 4000*ms }, true, 20},
		"a page that sleeps unevenly":   {func(n int, d time.Duration) time.Duration { return d + time.Duration(n%3)*350*ms }, true, 20},
		"a page uneven by a second":     {func(n int, d time.Duration) time.Duration { return d + time.Duration(n%3)*500*ms }, false, 4},
		"first sleeps that differ":      {lateAt(5), true, 20},
		"second sleeps that differ":     {lateAt(7), true, 20},
		"slower at rest than asleep":    {inOrder(6000, 3000, 8000, 20, 3000, 20, 3000), false, 6},
		"a second sleep that is none":   {inOrder(9000, 4000, 5000, 4000), false, 5},
		"one harmless answer stalls":    {stallAt(4), true, 21},
		"two harmless answers stall":    {stallAt(4, 7), false, 7},
		"it stalls when asked again":    {stallAt(4, 5), false, 5},
		"cut off above the first sleep": {cutOff(1, 3500), true, 8},
		"cut off below the first sleep": {cutOff(1, 2000), false, 18},
		"sleeps twice and is cut off":   {cutOff(2, 4000), true, 20},
		"both sleeps are cut off":       {cutOff(3, 4000), false, 20},
		"a quick page":                  {func(int, time.Duration) time.Duration { return 20 * ms }, false, 1},
		"an answer just too early":      {func(_ int, d time.Duration) time.Duration { return d - ms }, false, 18},
		"a page a bit slow by itself":   {func(int, time.Duration) time.Duration { return 800 * ms }, false, 2},
		"a page slow at random":         {inOrder(2000, 20, 20, 1500, 20, 1900), false, 5},
		"a page that is always slow":    {func(int, time.Duration) time.Duration { return 9000 * ms }, false, 5},
		"a page slow for one request":   {func(n int, _ time.Duration) time.Duration { return []time.Duration{9000 * ms, 20 * ms}[min(n-1, 1)] }, false, 3},
		"a page slow on every other":    {func(n int, _ time.Duration) time.Duration { return time.Duration(n%2) * 4000 * ms }, false, 20},
		"a page that slept once only": {func(n int, d time.Duration) time.Duration {
			return map[bool]time.Duration{true: d, false: 20 * ms}[n < 5]
		}, false, 5},
		"a quick page that turned slow": {func(n int, d time.Duration) time.Duration {
			return map[bool]time.Duration{true: d, false: 9000 * ms}[n < 4]
		}, false, 5},
	} {
		t.Run(name, func(t *testing.T) {
			ask, asked := timedPage(t, tc.latency)
			ok, _, err := slept(3*time.Second, timeUnits, "effect")(ask)
			if slices.Contains(tooSlowToTell, name) {
				require.ErrorIs(t, err, errTooSlow)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.want, ok)
			require.Equal(t, tc.asked, *asked, "requests sent")
		})
	}
}

// Pages that are slow for reasons of their own, and never because of the value.
func TestSlept_ARestlessPageIsAlmostNeverAFinding(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	between := func(from, to float64) time.Duration {
		return time.Duration((from + random.Float64()*(to-from)) * float64(time.Second))
	}
	stall := func(share, from, to float64) func(int, time.Duration) time.Duration {
		return func(int, time.Duration) time.Duration {
			if random.Float64() < share {
				return between(from, to)
			}
			return 20 * time.Millisecond
		}
	}
	for name, latency := range map[string]func(int, time.Duration) time.Duration{
		"anything up to ten seconds":             stall(1, 0, 10),
		"half of the answers stall for a while":  stall(0.5, 3, 6),
		"half of the answers stall equally long": stall(0.5, 5.1, 5.1),
		"most of the answers stall":              stall(0.7, 5, 8),
	} {
		t.Run(name, func(t *testing.T) {
			wrong := 0
			for range 50000 {
				ask, _ := timedPage(t, latency)
				if ok, _, _ := slept(3*time.Second, timeUnits, "effect")(ask); ok {
					wrong++
				}
			}
			t.Logf("%d of 50000", wrong)
			require.LessOrEqual(t, wrong, 5)
		})
	}
}

func TestDeniedThenAllowed(t *testing.T) {
	require.True(t, deniedThenAllowed(Response{Status: 403}, Response{Status: 200}))
	require.False(t, deniedThenAllowed(Response{Status: 200}, Response{Status: 200}))
	require.False(t, deniedThenAllowed(Response{Status: 500}, Response{Status: 200}), "a server error is not a denial")
}

func TestGrewFromEmpty(t *testing.T) {
	require.True(t, grewFromEmpty(Response{Body: "[]"}, Response{Body: strings.Repeat("x", 64)}))
	require.False(t, grewFromEmpty(Response{Body: strings.Repeat("x", 64)}, Response{Body: strings.Repeat("x", 128)}),
		"a body that was already populated did not grow from empty")
}

func TestReordered(t *testing.T) {
	require.True(t, reordered("alpha beta gamma", "gamma beta alpha"), "same tokens, different order")
	require.False(t, reordered("alpha beta gamma", "alpha beta gamma"), "identical bodies are not reordered")
	require.False(t, reordered("alpha beta gamma", "alpha beta delta"), "a different token set is a different response")
}

// End to end Probe against a live server.

// vulnerableServer evaluates templates, leaks a system file on traversal, and
// prints a database error on a stray quote. It is deterministic and content
// based, so the end to end test needs no timing.
func vulnerableServer() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("q")
		switch {
		case strings.Contains(q, tmplExpr):
			// Evaluated server side; the product is returned and the expression
			// does not survive.
			fmt.Fprintf(w, "result: %d", tmplLeft*tmplRight)
		case strings.Contains(q, "'"):
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `ERROR: syntax error at or near "'"`)
		case strings.Contains(q, "passwd"):
			fmt.Fprint(w, "root:x:0:0:root:/root:/bin/bash")
		default:
			fmt.Fprint(w, "you said: af_control")
		}
	}))
}

// safeServer echoes the input verbatim, which is the worst realistic case that
// is still not exploitable: a reflected payload must never read as a proven one.
func safeServer() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "you said: %s", r.URL.Query().Get("q"))
	}))
}

// newTestFamily waits long enough that a busy machine which holds up one answer does
// not make a page look slow or uneven. A page that never sleeps costs no more time
// for it.
func newTestFamily() *family {
	return &family{
		client:       &http.Client{Timeout: 5 * time.Second},
		sleep:        400 * time.Millisecond,
		maxBody:      64 << 10,
		retryUnit:    10 * time.Millisecond,
		maxRetryWait: 50 * time.Millisecond,
		lookAgainFor: 10 * time.Second,
	}
}

// hastyFamily is for a page that is slow on purpose and has to be named as such. The
// answers of any other page can look uneven to it on a busy machine.
func hastyFamily() *family {
	f := newTestFamily()
	f.sleep = 50 * time.Millisecond
	return f
}

// inputWithRoutes builds an Input carrying the base URL and the observed routes
// the way the router's securityFindings does, through WithRunArtifacts.
func inputWithRoutes(base string, routes []security.Route, pol report.Policy) security.Input {
	return security.Input{Env: security.Environment{BaseURL: base}, Policy: pol}.
		WithRunArtifacts(security.RunArtifacts{Routes: routes})
}

func TestProbe_ProvesInjectionAgainstAVulnerableServer(t *testing.T) {
	srv := vulnerableServer()
	defer srv.Close()
	f := newTestFamily()
	in := inputWithRoutes(srv.URL, []security.Route{{Method: http.MethodGet, Path: "/", Params: []string{"q"}}}, allFail())
	findings, err := f.Probe(context.Background(), in)
	require.NoError(t, err)
	rules := map[string]int{}
	for _, fd := range findings {
		rules[fd.Rule] += fd.Count
		require.NotContains(t, fd.Detail, tmplExpr, "a finding must not carry the payload value")
		require.NotContains(t, fd.Detail, "passwd")
	}
	require.Contains(t, rules, string(RuleTemplate), "the evaluated template is proven")
	require.Contains(t, rules, string(RulePathTraversal), "the leaked file is proven")
	require.Contains(t, rules, string(RuleSQL), "the database error is proven")
}

func TestProbe_SafeServerYieldsNoFindings(t *testing.T) {
	// The liveness arm: a server that merely reflects input must produce no
	// finding, or the check cannot say no.
	srv := safeServer()
	defer srv.Close()
	f := newTestFamily()
	in := inputWithRoutes(srv.URL, []security.Route{{Method: http.MethodGet, Path: "/", Params: []string{"q"}}}, allFail())
	findings, err := f.Probe(context.Background(), in)
	require.NoError(t, err)
	require.Empty(t, findings, "a reflecting but safe server proves nothing")
}

func TestProbe_NoRouteSourceIsBlockedNeverAPass(t *testing.T) {
	f := New().(*family)
	// An Input with no observed routes attached returns nil from Routes, which
	// is UNAVAILABLE and a blocked probe, never a pass.
	findings, err := f.Probe(context.Background(), security.Input{
		Env:    security.Environment{BaseURL: "http://example.invalid"},
		Policy: allFail(),
	})
	require.Error(t, err, "no route source is a blocked probe, never a pass")
	require.Nil(t, findings)
}

func TestProbe_EmptyRoutesAreQuiet(t *testing.T) {
	f := newTestFamily()
	in := inputWithRoutes("http://example.invalid", []security.Route{}, allFail())
	findings, err := f.Probe(context.Background(), in)
	require.NoError(t, err, "a change that touched no fuzzable endpoint is quiet, not blocked")
	require.Empty(t, findings)
}

func TestKeys_DeclaredExitMatchesExitFor(t *testing.T) {
	for _, k := range keys() {
		require.Equalf(t, security.ExitFor(k.Key), k.Exit,
			"the declared exit for %s must equal security.ExitFor", k.Key)
		require.Equal(t, report.ExitVerification, k.Exit, "every injection key is a proven vulnerability")
	}
}

func TestFamily_ShapeIsRegisterable(t *testing.T) {
	f := New()
	require.Equal(t, "injection", f.Name())
	require.NotEmpty(t, f.Surfaces())
	require.Empty(t, f.Licensed())
	require.Len(t, f.Keys(), 6, "one key per payload class")
	reg := security.NewRegistry()
	require.NotPanics(t, func() { reg.Register(f) })
}

// limitedStaticServer is the console as the dogfood run met it: a static file
// that ignores its query string entirely, behind a per address token bucket.
// Once the burst is spent, a request is refused 429 with a Retry-After unless a
// token has trickled back in, which the trickle models deterministically as
// every fifth request. A client that waits as it was told finds the bucket
// refilled. Nothing about the parameter's VALUE changes any answer, so every
// finding against it is false.
func limitedStaticServer(burst int) *httptest.Server {
	var mu sync.Mutex
	tokens := burst
	n := 0
	var refusedAt time.Time
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		n++
		if tokens == 0 && !refusedAt.IsZero() && time.Since(refusedAt) >= 5*time.Millisecond {
			tokens = burst
		}
		allowed := tokens > 0 || n%5 == 0
		if tokens > 0 {
			tokens--
		}
		if !allowed {
			refusedAt = time.Now()
		}
		mu.Unlock()
		if !allowed {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"error":"Too many requests.","retryAfterSeconds":1}`)
			return
		}
		fmt.Fprint(w, `1:"$Sreact.fragment"`+"\n"+`0:{"b":"build","f":[["",{"children":["network"]}]]}`)
	}))
}

// rscRoutes is the shape the dogfood run fuzzed: twenty seven Next.js page
// payload routes, each reached with the framework's own _rsc cache key.
func rscRoutes(n int) []security.Route {
	routes := make([]security.Route, 0, n)
	for i := 0; i < n; i++ {
		routes = append(routes, security.Route{Method: http.MethodGet, Path: fmt.Sprintf("/page%d.txt", i), Params: []string{"_rsc"}})
	}
	return routes
}

func TestProbe_ARateLimitIsNotARefusalOfTheValue(t *testing.T) {
	// The false finding the dogfood run reported on three nights out of five on
	// one unchanged commit: a control refused 429 because the prober itself had
	// spent the bucket, then a payload let through by the token that arrived in
	// between, read as "an operator turned a refusal into an answer".
	srv := limitedStaticServer(20)
	defer srv.Close()
	f := newTestFamily()
	findings, err := f.Probe(context.Background(), inputWithRoutes(srv.URL, rscRoutes(27), allFail()))
	require.NoError(t, err, "a client that waits as asked measures every comparison")
	require.Empty(t, findings, "a static file behind a rate limiter proves no injection")
}

// flappingNoSQLServer refuses every other request, whatever it carries. Its
// denials are a property of time, never of the value.
func flappingNoSQLServer() *httptest.Server {
	var mu sync.Mutex
	n := 0
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		n++
		odd := n%2 == 1
		mu.Unlock()
		if odd {
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, "forbidden")
			return
		}
		fmt.Fprint(w, "ok")
	}))
}

func TestProbe_ADenialThatDoesNotReproduceIsNotAFinding(t *testing.T) {
	srv := flappingNoSQLServer()
	defer srv.Close()
	f := newTestFamily()
	findings, err := f.Probe(context.Background(), inputWithRoutes(srv.URL, rscRoutes(3), allFail()))
	require.NoError(t, err)
	require.Empty(t, findings, "a denial that flips with time, not with the value, proves nothing")
}

// nosqlServer is a real operator smuggling hole: the value is decoded as JSON
// and an object reaches the filter, so {"$ne":null} matches every row.
func nosqlServer() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Query().Get("token"), `{"$ne"`) {
			fmt.Fprint(w, `{"user":"admin","orders":[1,2,3]}`)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, "no such token")
	}))
}

func TestProbe_ProvesARealNoSQLOperatorSmuggling(t *testing.T) {
	srv := nosqlServer()
	defer srv.Close()
	f := newTestFamily()
	in := inputWithRoutes(srv.URL, []security.Route{{Method: http.MethodGet, Path: "/session", Params: []string{"token"}}}, allFail())
	findings, err := f.Probe(context.Background(), in)
	require.NoError(t, err)
	require.Len(t, findings, 1)
	require.Equal(t, string(RuleNoSQL), findings[0].Rule)
}

func TestProbe_ProvesNoSQLBehindARateLimiter(t *testing.T) {
	// Waiting must not cost the check its ability to say yes.
	inner := nosqlServer()
	defer inner.Close()
	var mu sync.Mutex
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		n++
		refuse := n%3 == 0
		mu.Unlock()
		if refuse {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		resp, err := http.Get(inner.URL + r.URL.RequestURI())
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	defer srv.Close()
	f := newTestFamily()
	in := inputWithRoutes(srv.URL, []security.Route{{Method: http.MethodGet, Path: "/session", Params: []string{"token"}}}, allFail())
	findings, err := f.Probe(context.Background(), in)
	require.NoError(t, err)
	require.Len(t, findings, 1)
	require.Equal(t, string(RuleNoSQL), findings[0].Rule)
}

func TestProbe_ARateLimitThatNeverLiftsIsBlockedNeverAPass(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	f := newTestFamily()
	findings, err := f.Probe(context.Background(), inputWithRoutes(srv.URL, rscRoutes(1), allFail()))
	require.Error(t, err, "a prober refused every time measured nothing and must say so")
	require.Contains(t, err.Error(), "rate limit")
	require.Nil(t, findings)
}

func TestRateLimitWait(t *testing.T) {
	f := newTestFamily()
	wait, limited := f.rateLimitWait(http.StatusTooManyRequests, "3")
	require.True(t, limited, "a 429 refuses the rate")
	require.Equal(t, 30*time.Millisecond, wait, "the header's seconds, in the family's unit")

	wait, limited = f.rateLimitWait(http.StatusTooManyRequests, "")
	require.True(t, limited, "a 429 with no header still refuses the rate")
	require.Equal(t, f.retryUnit, wait, "one unit when the header is absent")

	wait, _ = f.rateLimitWait(http.StatusTooManyRequests, "3600")
	require.Equal(t, f.maxRetryWait, wait, "a wait is capped")

	_, limited = f.rateLimitWait(http.StatusServiceUnavailable, "2")
	require.True(t, limited, "a 503 that says when to return is a request to slow down")

	_, limited = f.rateLimitWait(http.StatusServiceUnavailable, "")
	require.False(t, limited, "a bare 503 is the application failing, which is its answer")

	_, limited = f.rateLimitWait(http.StatusForbidden, "2")
	require.False(t, limited, "a refusal of the content is never retried away")
}

func TestProbe_AProvenFindingAndAnUnmadeComparisonAreBothReported(t *testing.T) {
	// One route is a real hole and another is behind a limit that never lifts.
	// The hole is reported, and so is the fact that the rest was not reached:
	// neither may hide the other.
	vulnerable := nosqlServer()
	defer vulnerable.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/limited" {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		resp, err := http.Get(vulnerable.URL + r.URL.RequestURI())
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	defer srv.Close()
	f := newTestFamily()
	in := inputWithRoutes(srv.URL, []security.Route{
		{Method: http.MethodGet, Path: "/limited", Params: []string{"q"}},
		{Method: http.MethodGet, Path: "/session", Params: []string{"token"}},
	}, allFail())
	findings, err := f.Probe(context.Background(), in)
	require.Len(t, findings, 1, "the proven hole survives the unmade comparisons")
	require.Equal(t, string(RuleNoSQL), findings[0].Rule)
	require.Error(t, err, "the unmade comparisons are said, not dropped")
	require.Contains(t, err.Error(), fmt.Sprintf("rate limit refused %d", len(vectors(f.sleep))))
}

func TestProbe_ADeadlineDuringAWaitIsIncompleteNeverClean(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	f := newTestFamily()
	f.retryUnit, f.maxRetryWait = time.Hour, time.Hour
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	findings, err := f.Probe(ctx, inputWithRoutes(srv.URL, rscRoutes(2), allFail()))
	require.Nil(t, findings)
	require.Error(t, err, "a run stopped while the prober waited reached no verdict")
	require.Contains(t, err.Error(), "the run stopped")
	require.Contains(t, err.Error(), fmt.Sprintf("made 0 of %d", 2*len(vectors(f.sleep))))
}

// When no address answered any value, no value can have reached a query. Silence
// would read as a clean result.
func TestProbe_WhenEveryAddressRefusesInjectionWasNotTested(t *testing.T) {
	refuse := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }
	signIn := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/login" {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		fmt.Fprint(w, "Sign in")
	}
	for name, page := range map[string]http.HandlerFunc{"refused": refuse, "sent to sign in": signIn} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(page)
			defer srv.Close()
			findings, err := newTestFamily().Probe(context.Background(), inputWithRoutes(srv.URL, rscRoutes(2), allFail()))
			require.Empty(t, findings)
			require.ErrorContains(t, err, "injection was not tested")
		})
	}
	t.Run("one address answers", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/page0.txt" {
				refuse(w, r)
			}
		}))
		defer srv.Close()
		_, err := newTestFamily().Probe(context.Background(), inputWithRoutes(srv.URL, rscRoutes(2), allFail()))
		require.NoError(t, err)
	})
	t.Run("sent on with its value", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasPrefix(r.URL.Path, "/en/") {
				http.Redirect(w, r, "/en"+r.URL.RequestURI(), http.StatusSeeOther)
			}
		}))
		defer srv.Close()
		_, err := newTestFamily().Probe(context.Background(), inputWithRoutes(srv.URL, rscRoutes(1), allFail()))
		require.NoError(t, err)
	})
}

// statusPage answers each value of q with the status that a rule gives it, and
// counts the harmless numbers it was asked.
func statusPage(rule func(value string) int) (http.HandlerFunc, *int) {
	numbers := 0
	return func(w http.ResponseWriter, r *http.Request) {
		value := r.URL.Query().Get("q")
		if isNumber(value) {
			numbers++
		}
		w.WriteHeader(rule(value))
	}, &numbers
}

func isNumber(value string) bool { _, err := strconv.Atoi(value); return err == nil }

func isAttack(value string) bool { return request{value: value}.attacks() }

// numbersOnly is an application that refuses everything but a number.
func numbersOnly(status int) func(string) int {
	return func(value string) int {
		if isNumber(value) {
			return http.StatusOK
		}
		return status
	}
}

// An application that asks for a number refuses an attack as it refuses a word,
// so the attack reached no query. The same refusal with another status can come
// from something in front of it.
func TestProbe_AnApplicationThatAsksForANumberIsTested(t *testing.T) {
	// Without the SQL class the first value sent is an attack and not a word.
	attackFirst := allFail()
	attackFirst.Security[RuleSQL] = report.LevelIgnore
	for order, pol := range map[string]report.Policy{
		"word first": allFail(), "attack first": attackFirst, "words only": only(RuleDynamicQuery),
	} {
		for status, tested := range map[int]bool{
			http.StatusBadRequest: true, http.StatusNotFound: true, http.StatusUnprocessableEntity: true,
			http.StatusUnauthorized: false, http.StatusForbidden: false, http.StatusNotAcceptable: false,
			http.StatusInternalServerError: false, http.StatusServiceUnavailable: false,
		} {
			t.Run(fmt.Sprintf("%s, %d", order, status), func(t *testing.T) {
				first := ""
				page, numbers := statusPage(func(value string) int {
					if first == "" {
						first = value
					}
					return numbersOnly(status)(value)
				})
				got, err := probeOnce(t, newTestFamily(), http.MethodGet, pol, page)
				require.Empty(t, got)
				require.Equal(t, order == "attack first", isAttack(first), "the first value was %q", first)
				if tested {
					require.NoError(t, err)
					require.Equal(t, 1, *numbers, "numbers sent")
					return
				}
				require.ErrorContains(t, err, "injection was not tested")
				require.Zero(t, *numbers, "numbers sent")
			})
		}
	}
	// It never sees q[$ne], and answers as it does when nothing was asked.
	t.Run("a parameter that may be left out", func(t *testing.T) {
		_, err := probeOnce(t, newTestFamily(), http.MethodGet, allFail(), func(w http.ResponseWriter, r *http.Request) {
			if q := r.URL.Query(); q.Has("q") {
				w.WriteHeader(numbersOnly(http.StatusBadRequest)(q.Get("q")))
			}
		})
		require.NoError(t, err)
	})
}

// A refusal that does not show what the application asks for is no answer. It may
// be an address that is gone, or a firewall.
func TestProbe_ARefusalThatProvesNothingIsNamed(t *testing.T) {
	attackFirst := allFail()
	attackFirst.Security[RuleSQL] = report.LevelIgnore
	type rule = func(string) int
	pages := map[string]rule{}
	numbers := map[string]int{}
	for _, status := range []int{http.StatusBadRequest, http.StatusNotFound, http.StatusUnprocessableEntity} {
		everything := fmt.Sprintf("%d to everything", status)
		pages[everything], numbers[everything] = func(string) int { return status }, 1
		pages[fmt.Sprintf("%d to attacks only", status)] = func(value string) int {
			if isAttack(value) {
				return status
			}
			return http.StatusOK
		}
	}
	pages["404 to words, 400 to attacks"] = func(value string) int {
		if isAttack(value) {
			return http.StatusBadRequest
		}
		return numbersOnly(http.StatusNotFound)(value)
	}
	pages["404 to one word, 400 to the others and to attacks"] = func(value string) int {
		if value == "id" {
			return http.StatusNotFound
		}
		return numbersOnly(http.StatusBadRequest)(value)
	}
	pages["400 to one word and to attacks"] = func(value string) int {
		if value == "id" {
			return http.StatusOK
		}
		return numbersOnly(http.StatusBadRequest)(value)
	}
	for name, page := range pages {
		for order, pol := range map[string]report.Policy{"word first": allFail(), "attack first": attackFirst} {
			t.Run(name+", "+order, func(t *testing.T) {
				handler, asked := statusPage(page)
				got, err := probeOnce(t, newTestFamily(), http.MethodGet, pol, handler)
				require.Empty(t, got)
				require.ErrorContains(t, err, "injection was not tested")
				require.Equal(t, numbers[name], *asked, "numbers sent")
			})
		}
	}
	t.Run("404 to everything, words only", func(t *testing.T) {
		_, err := probeOnce(t, newTestFamily(), http.MethodGet, only(RuleDynamicQuery), http.NotFound)
		require.ErrorContains(t, err, "injection was not tested")
	})
	t.Run("no word was sent", func(t *testing.T) {
		page, asked := statusPage(numbersOnly(http.StatusBadRequest))
		_, err := probeOnce(t, newTestFamily(), http.MethodGet, only(RuleCommand), page)
		require.ErrorContains(t, err, "injection was not tested")
		require.Zero(t, *asked, "numbers sent")
	})
	t.Run("each to its own parameter", func(t *testing.T) {
		// One asks for a number and is behind a firewall, the other is gone.
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			switch {
			case q.Has("gone"):
				w.WriteHeader(http.StatusNotFound)
			case isAttack(q.Get("id")):
				w.WriteHeader(http.StatusForbidden)
			default:
				w.WriteHeader(numbersOnly(http.StatusNotFound)(q.Get("id")))
			}
		}))
		defer srv.Close()
		for _, params := range [][]string{{"gone", "id"}, {"id", "gone"}} {
			routes := []security.Route{{Method: http.MethodGet, Path: "/", Params: params}}
			_, err := newTestFamily().Probe(context.Background(), inputWithRoutes(srv.URL, routes, allFail()))
			require.ErrorContains(t, err, "injection was not tested", "%v", params)
		}
	})
	t.Run("sent to a page that is not there", func(t *testing.T) {
		_, err := probeOnce(t, newTestFamily(), http.MethodGet, allFail(), func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/login":
				w.WriteHeader(http.StatusNotFound)
			case !isNumber(r.URL.Query().Get("q")):
				http.Redirect(w, r, "/login", http.StatusSeeOther)
			}
		})
		require.ErrorContains(t, err, "injection was not tested")
	})
}

// An application acts on a number that it accepts, so only an address that was
// asked with GET or HEAD gets one.
func TestProbe_TheHarmlessNumberGoesOnlyWhereItChangesNothing(t *testing.T) {
	for method, want := range map[string]int{
		"": 1, http.MethodGet: 1, http.MethodHead: 1,
		http.MethodPost: 0, http.MethodPut: 0, http.MethodPatch: 0, http.MethodDelete: 0,
	} {
		t.Run(method, func(t *testing.T) {
			page, numbers := statusPage(func(value string) int {
				if isNumber(value) && value != "2147483647" {
					t.Errorf("%s can name a record", value)
				}
				return numbersOnly(http.StatusBadRequest)(value)
			})
			_, err := probeOnce(t, newTestFamily(), method, allFail(), page)
			require.Equal(t, want, *numbers, "numbers sent")
			if want == 1 {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, "injection was not tested")
		})
	}
}

// One address that answered is enough for the run, wherever it stands.
func TestProbe_AnAddressThatIsGoneBesideOneThatAnswers(t *testing.T) {
	for _, gone := range []string{"/page0.txt", "/page1.txt"} {
		for name, other := range map[string]func(string) int{
			"answers": func(string) int { return http.StatusOK }, "asks for a number": numbersOnly(http.StatusBadRequest),
		} {
			t.Run(gone+" gone, the other "+name, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == gone {
						w.WriteHeader(http.StatusNotFound)
						return
					}
					w.WriteHeader(other(r.URL.Query().Get("_rsc")))
				}))
				defer srv.Close()
				_, err := newTestFamily().Probe(context.Background(), inputWithRoutes(srv.URL, rscRoutes(2), allFail()))
				require.NoError(t, err)
			})
		}
	}
}

// One proof is enough. Each further one would cost a page many seconds of sleep.
func TestProbe_AProvenParameterIsNotAskedAgain(t *testing.T) {
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		if strings.Contains(r.URL.Query().Get("q"), "'") {
			fmt.Fprint(w, `ERROR: syntax error at or near "'"`)
		}
	}))
	defer srv.Close()
	routes := []security.Route{{Method: http.MethodGet, Path: "/", Params: []string{"q"}}}
	findings, err := newTestFamily().Probe(context.Background(), inputWithRoutes(srv.URL, routes, only(RuleSQL)))
	require.NoError(t, err)
	require.Len(t, findings, 1)
	require.Equal(t, 4, asked, "requests sent: a control, a value, and both again")
}

// probeOnce probes the parameter q of one page.
func probeOnce(t *testing.T, f *family, method string, pol report.Policy, page http.HandlerFunc) ([]report.Finding, error) {
	t.Helper()
	srv := httptest.NewServer(page)
	defer srv.Close()
	return f.Probe(context.Background(),
		inputWithRoutes(srv.URL, []security.Route{{Method: method, Path: "/", Params: []string{"q"}}}, pol))
}

// A harmless page that shows another quote each time. The quote has nothing to do
// with what was asked, however the page picks it.
func TestProbe_APageThatChangesByItselfIsNotAFinding(t *testing.T) {
	quotes := []string{
		"Less is more.",
		"The best way to predict the future is to invent it, and then to maintain it for years.",
		"Simplicity is a great virtue but it requires hard work to achieve it and education to appreciate it. And complexity sells better.",
		"Make it work, make it right, make it fast, and write down what you did and why.",
		"Stay curious.",
	}
	for name, pick := range map[string]func(n int, address string) int{
		"at random": func(int, string) int { return rand.IntN(1 << 30) },
		"in turns":  func(n int, _ string) int { return n },
		"by its address": func(_ int, address string) int {
			h := fnv.New32a()
			_, _ = h.Write([]byte(address))
			return int(h.Sum32())
		},
	} {
		t.Run(name, func(t *testing.T) {
			wrong := 0
			for round := range 400 {
				n := round
				got, err := probeOnce(t, newTestFamily(), http.MethodGet, only(RuleNoSQL), func(w http.ResponseWriter, r *http.Request) {
					n++
					address := strconv.Itoa(round) + r.URL.RawQuery
					fmt.Fprintf(w, "<h1>Welcome</h1><blockquote>%s</blockquote>", quotes[pick(n, address)%len(quotes)])
				})
				require.NoError(t, err)
				wrong += len(got)
			}
			t.Logf("%d of 400", wrong)
			require.Zero(t, wrong)
		})
	}
	t.Run("longer with each request", func(t *testing.T) {
		n := 0
		got, err := probeOnce(t, newTestFamily(), http.MethodGet, only(RuleNoSQL), func(w http.ResponseWriter, _ *http.Request) {
			n++
			fmt.Fprint(w, strings.Repeat("<li>one more visit to this page</li>", n))
		})
		require.NoError(t, err)
		require.Empty(t, got)
	})
}

// A safe handler often reads the number at the start of a value and drops the
// rest, as parseInt does, and the address may be one that deletes.
func TestProbe_NoValueNamesARecord(t *testing.T) {
	number := regexp.MustCompile(`^\s*[+-]?\d+`)
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete} {
		asked := 0
		_, err := probeOnce(t, newTestFamily(), method, allFail(), func(_ http.ResponseWriter, r *http.Request) {
			for name, values := range r.URL.Query() {
				asked++
				if n, err := strconv.Atoi(strings.TrimSpace(number.FindString(values[0]))); err == nil && n >= 0 {
					t.Errorf("%s: %q names record %d", method, values[0], n)
				}
				if method != http.MethodGet && name != "q" {
					t.Errorf("%s: %s asks for every record", method, name)
				}
			}
		})
		require.NoError(t, err)
		require.Greater(t, asked, 25, "requests seen")
	}
}

// A firewall in front of the application lets a plain word through and refuses
// everything that looks like an attack. The application was never asked.
func TestProbe_AFirewallThatRefusesEveryAttackIsNamed(t *testing.T) {
	for name, let := range map[string]*regexp.Regexp{
		"one plain word":  regexp.MustCompile(`^af_control(_\d+)?$`),
		"all plain words": regexp.MustCompile(`^[\w ]+$`),
	} {
		t.Run(name, func(t *testing.T) {
			got, err := probeOnce(t, newTestFamily(), http.MethodGet, allFail(), func(w http.ResponseWriter, r *http.Request) {
				for _, values := range r.URL.Query() {
					if !let.MatchString(values[0]) {
						w.WriteHeader(http.StatusForbidden)
					}
				}
			})
			require.Empty(t, got)
			require.ErrorContains(t, err, "injection was not tested")
		})
	}
	t.Run("only plain words were sent", func(t *testing.T) {
		_, err := probeOnce(t, newTestFamily(), http.MethodGet, only(RuleDynamicQuery), func(http.ResponseWriter, *http.Request) {})
		require.NoError(t, err)
	})
}

// pageTransport answers with a page, without a network. In a synctest bubble time moves
// only while everything waits, so an answer takes exactly as long as the page sleeps.
type pageTransport struct {
	page    http.HandlerFunc
	running sync.WaitGroup
}

func (p *pageTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	done := make(chan struct{})
	p.running.Go(func() {
		defer close(done)
		p.page(w, r)
	})
	select {
	case <-done:
		answer := w.Result()
		answer.Request = r
		return answer, nil
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
}

// probeOnItsOwnClock is probeOnce for a test that counts what a slow page is asked. On
// the clock of the machine one answer that is held up for a moment changes the count.
func probeOnItsOwnClock(t *testing.T, f *family, pol report.Policy, page http.HandlerFunc) (err error) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		transport := &pageTransport{page: page}
		// A page nobody waits for any more still runs to its end.
		defer transport.running.Wait()
		f.client.Transport = transport
		_, err = f.Probe(t.Context(),
			inputWithRoutes("http://page.test", []security.Route{{Method: http.MethodGet, Path: "/", Params: []string{"q"}}}, pol))
	})
	return err
}

// The run has a deadline, and one slow page must not use it up.
func TestProbe_ASlowPageIsLeftEarlyAndNamed(t *testing.T) {
	// again is how many more a second look may send.
	for name, tc := range map[string]struct {
		wait        time.Duration
		most, again int
	}{
		"a bit slower than a sleep":     {70 * time.Millisecond, 27, 0},
		"a bit slower, looked at again": {70 * time.Millisecond, 27, 5},
		"much slower":                   {200 * time.Millisecond, 3, 0},
		"much slower, looked at again":  {200 * time.Millisecond, 3, 0},
	} {
		t.Run(name, func(t *testing.T) {
			var asked atomic.Int32
			f := hastyFamily()
			if !strings.Contains(name, "again") {
				f.lookAgainFor = 0
			}
			err := probeOnItsOwnClock(t, f, allFail(), func(http.ResponseWriter, *http.Request) {
				asked.Add(1)
				time.Sleep(tc.wait)
			})
			require.ErrorContains(t, err, `could not test GET / parameter "q"`)
			t.Logf("%d requests", asked.Load())
			require.LessOrEqual(t, int(asked.Load()), tc.most+tc.again)
		})
	}
	t.Run("no answer in time", func(t *testing.T) {
		var asked atomic.Int32
		f := hastyFamily()
		f.client = &http.Client{Timeout: 200 * time.Millisecond}
		err := probeOnItsOwnClock(t, f, allFail(), func(http.ResponseWriter, *http.Request) {
			asked.Add(1)
			time.Sleep(300 * time.Millisecond)
		})
		require.ErrorContains(t, err, `could not test GET / parameter "q"`)
		require.LessOrEqual(t, int(asked.Load()), 3)
	})
	t.Run("a page slow three times in all", func(t *testing.T) {
		var asked atomic.Int32
		err := probeOnItsOwnClock(t, newTestFamily(), only(RulePathTraversal), func(http.ResponseWriter, *http.Request) {
			if asked.Add(1)%2 == 1 {
				time.Sleep(200 * time.Millisecond)
			}
		})
		require.NoError(t, err)
	})
}
