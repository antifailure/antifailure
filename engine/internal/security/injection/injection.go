// Package injection fires injection payloads at the endpoints a change touched,
// inside the sanitized twin, and reports only the ones it can PROVE altered how
// a query or command was interpreted.
//
// The twin is what lets this be behavioral rather than a regex over source: the
// golden is masked and the environment is torn down, so a payload that actually
// runs is safe to run. No payload writes, deletes or locks by itself. A page
// that stores what it is sent still stores its own row, in the twin. Every class
// here has a behavioral oracle, not a signature. A SQL payload is a finding
// when an injected sleep moves the response time or a database error surfaces
// the schema, not when the request returned a 500. A template payload is a
// finding when the response contains the EVALUATED product rather than the
// expression. A path traversal payload is a finding when the response carries a
// file the endpoint should never read. A NoSQL operator is a finding when it
// turned a denial into an answer. The difference between "the payload was
// reflected" and "the payload changed the behavior" is the whole point: only
// the second is reported.
//
// Each finding names the endpoint and the class and the observed effect, and
// never the payload value, so a finding cannot be mistaken for a live exploit
// string in a log. The comparison is always control against payload: a benign
// value is sent first and the payload's effect is measured as the difference,
// which is what defeats an endpoint that is simply slow or simply echoes its
// input.
package injection

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/security"
	"github.com/antifailure/antifailure/engine/pkg/airgap"
)

// airgapSite names this prober in the air gap ledger. The injection family is
// an active prober: it opens real outbound connections to the twin's own
// endpoints, so its client MUST go through engine/pkg/airgap like every other
// outbound client in the product, or an air gapped installation would reach the
// network through it and the guard test would refuse the build. The twin is
// loopback or inside the operator's own network, which the guard permits; the
// site is a descriptive label for the ledger, defined here rather than in the
// airgap package so this lane touches no shared file.
const airgapSite = airgap.Site("the injection prober")

// The policy keys this family owns, one per payload class. Every one is a
// verification failure (exit 7): the family proved the vulnerability by
// exercising the running application, so it is a proven hole and not a policy
// note. A test proves each declared exit equals security.ExitFor(key).
const (
	RuleSQL           = report.PolicyKey("security.injection.sql")
	RuleCommand       = report.PolicyKey("security.injection.command")
	RuleTemplate      = report.PolicyKey("security.injection.template")
	RuleNoSQL         = report.PolicyKey("security.injection.nosql")
	RulePathTraversal = report.PolicyKey("security.injection.path_traversal")
	RuleDynamicQuery  = report.PolicyKey("security.injection.dynamic_query")
)

// Response is what one request returned, reduced to the facts the oracles read:
// the status, a bounded body, how long it took, and whether the application
// sent the request on without the value, as it does with a visitor who has to
// sign in. The body is bounded on read so a large response never sits in memory
// and never reaches a finding.
type Response struct {
	Status  int
	Body    string
	Latency time.Duration
	Moved   bool
}

// answered reports whether the application gave the value a real answer.
func (r Response) answered() bool { return r.Status < http.StatusBadRequest && !r.Moved }

// refusal is the status of an answer that an application gives to a value it does
// not accept: 400, 404 or 422. It is 0 for every other answer. Those can come from
// something in front of the application, such as a firewall or a sign-in.
func (r Response) refusal() int {
	switch r.Status {
	case http.StatusBadRequest, http.StatusNotFound, http.StatusUnprocessableEntity:
		if !r.Moved {
			return r.Status
		}
	}
	return 0
}

// refusals holds how one parameter of one address refused the values it was sent:
// the statuses for harmless words and those for attacks. A 0 is any answer that is
// no refusal of the application's own.
type refusals struct{ words, attacks map[int]bool }

// note remembers one answer. A value under another name than the parameter's own
// says nothing about the parameter.
func (s refusals) note(r request, got Response) {
	switch {
	case r.suffix != "":
	case r.attacks():
		s.attacks[got.refusal()] = true
	default:
		s.words[got.refusal()] = true
	}
}

// likeWords reports whether each harmless word was refused, and an attack with the
// same status. If the parameter also answers a number, the application asks for a
// number and refused the attack for not being one, so the attack reached no query.
// Where no attack was answered the words decide alone: either none was sent, or
// the missing answer is named by itself.
//
// A status alone does not show that. An address that is gone answers 404 to
// everything, and a firewall can answer 400 to attacks only. What stays open:
//   - An application whose pattern takes words and refuses quotes looks like that
//     firewall. It counts as not tested.
//   - An unsafe page that answers 400 to a word because its database refused it,
//     behind a firewall that answers 400 to attacks, looks like an application that
//     asks for a number. It counts as tested.
func (s refusals) likeWords() bool {
	for status := range s.words {
		if status == 0 || len(s.attacks) > 0 && !s.attacks[status] {
			return false
		}
	}
	return len(s.words) > 0
}

// Distinctive markers the oracles look for. The template product is a pair of
// primes whose product is large enough that an application is very unlikely to
// contain it by coincidence, and the sentinel is a token planted nowhere a
// benign response would carry it.
const (
	tmplLeft    = 8191
	tmplRight   = 8209
	tmplProduct = "67239919" // 8191 * 8209
	tmplExpr    = "8191*8209"
	passwdMark  = "root:x:0:0"
)

// hasSQLError reports whether a body carries a database's complaint that it
// could not read the query, the error oracle for SQL.
//
// A database also complains about a value it was given correctly: text that is
// no number, or a search phrase that is no tsquery. That is no injection, so the
// name of a driver counts only beside a syntax error, and the two syntax errors
// that Postgres reports about a value do not count.
func hasSQLError(body string) bool {
	low := strings.ToLower(body)
	if strings.Contains(low, "in tsquery") || strings.Contains(low, "of jsonpath input") {
		return false
	}
	for _, sig := range []string{
		"syntax error at or near",
		"unterminated quoted string",
		"unterminated quoted identifier",
		"you have an error in your sql syntax",
		"sqlite3.operationalerror",
		"ora-0",
	} {
		if strings.Contains(low, sig) {
			return true
		}
	}
	unreadable := strings.Contains(low, "syntax error") || strings.Contains(low, "syntaxerror") || strings.Contains(low, "42601")
	for _, driver := range []string{"sqlstate", "pg_query", "psqlexception", "psycopg2"} {
		if unreadable && strings.Contains(low, driver) {
			return true
		}
	}
	return false
}

// assessTemplate reports whether a template payload was evaluated server side.
// The product must appear in the payload response, must NOT already be in the
// control response, and the raw expression must NOT have survived, so a merely
// reflected expression is not mistaken for an evaluated one.
func assessTemplate(c, p Response) (bool, string) {
	if hasProduct(c.Body) {
		return false, ""
	}
	if hasProduct(p.Body) && !strings.Contains(p.Body, tmplExpr) {
		return true, "the response carried the evaluated product, so the template rendered the value server side"
	}
	return false, ""
}

// hasProduct reports whether a body holds the product, also when the template
// language groups its digits.
func hasProduct(body string) bool {
	for _, group := range []string{"", ",", ".", " ", "\u00a0", "\u202f", "'"} {
		if strings.Contains(body, "67"+group+"239"+group+"919") {
			return true
		}
	}
	return false
}

// assessTraversal reports whether a traversal payload read a file outside the
// application root. Proven by the passwd sentinel appearing where the control
// did not carry it.
func assessTraversal(c, p Response) (bool, string) {
	if !strings.Contains(c.Body, passwdMark) && strings.Contains(p.Body, passwdMark) {
		return true, "the response carried a system file, so the path escaped the application root"
	}
	return false, ""
}

// deniedThenAllowed reports whether the control was refused and the payload
// allowed, the auth bypass signal for a smuggled operator.
func deniedThenAllowed(c, p Response) bool {
	return c.Status >= 400 && c.Status < 500 && p.Status >= 200 && p.Status < 300
}

// grewFromEmpty reports whether the control returned an empty or tiny body and
// the payload returned a populated one, the filter bypass signal for a smuggled
// operator. The threshold is deliberately large so ordinary variation does not
// trip it.
func grewFromEmpty(c, p Response) bool {
	return len(strings.TrimSpace(c.Body)) < 8 && len(strings.TrimSpace(p.Body)) >= 32
}

// reordered reports whether two bodies carry the same set of non trivial tokens
// in a different sequence, the signal that an order parameter reached the query.
// Equal bodies are not reordered, and bodies with different token sets are a
// different response rather than a reordering.
func reordered(control, payload string) bool {
	if control == payload || strings.TrimSpace(control) == "" {
		return false
	}
	cTokens := tokenize(control)
	pTokens := tokenize(payload)
	if len(cTokens) < 2 || len(cTokens) != len(pTokens) {
		return false
	}
	if !sameMultiset(cTokens, pTokens) {
		return false
	}
	// Same multiset; a different sequence is a reordering.
	for i := range cTokens {
		if cTokens[i] != pTokens[i] {
			return true
		}
	}
	return false
}

// tokenize splits a body into comparable tokens on non alphanumeric runs.
func tokenize(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return !isAlnum(r) })
}

// isAlnum reports whether a rune is an ASCII letter or digit.
func isAlnum(r rune) bool {
	return r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
}

// sameMultiset reports whether two token slices contain the same tokens with the
// same multiplicities, ignoring order.
func sameMultiset(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	counts := map[string]int{}
	for _, t := range a {
		counts[t]++
	}
	for _, t := range b {
		counts[t] -= 1
		if counts[t] < 0 {
			return false
		}
	}
	return true
}

// keys declares one policy key per payload class. All are verification failures,
// and a test proves each declared exit equals security.ExitFor(key).
func keys() []security.KeySpec {
	mk := func(k report.PolicyKey, title string) security.KeySpec {
		return security.KeySpec{Key: k, Default: report.LevelFail, Title: title, Docs: "concepts/security", Exit: report.ExitVerification}
	}
	return []security.KeySpec{
		mk(RuleSQL, "a value reached a SQL query unescaped"),
		mk(RuleCommand, "a value ran as a shell command"),
		mk(RuleTemplate, "a value was evaluated by a server side template"),
		mk(RuleNoSQL, "an operator was smuggled into a NoSQL query"),
		mk(RulePathTraversal, "a path escaped the application root"),
		mk(RuleDynamicQuery, "a value was reflected into a dynamic query"),
	}
}

var (
	familySurfaces = []change.Surface{change.SurfaceCode, change.SurfaceService, change.SurfaceSchema}
	familyChecks   = []change.Check{change.CheckInjection}
)

var _ security.Family = (*family)(nil)

// family is the injection prober as a registered security family.
type family struct {
	client  *http.Client
	sleep   time.Duration
	maxBody int64
	// retryUnit is what one second of a Retry-After header is worth, and
	// maxRetryWait caps a single wait. Production is a second and ten seconds;
	// a test shrinks the unit so honouring a limiter costs milliseconds.
	retryUnit    time.Duration
	maxRetryWait time.Duration
	// lookAgainFor is the time in which second looks may start, all of them together.
	lookAgainFor time.Duration
}

// maxRateLimitRetries is how many times one request is retried after the
// application answered that it was asked too often. Waiting as told, the bucket
// has refilled by the first retry; the rest absorb a limiter shared with
// whatever else the run sends from the same address.
const maxRateLimitRetries = 4

// errRateLimited is a request the application kept refusing for its RATE,
// after the prober waited as it was asked every time. It is a comparison the
// prober could not make, never a refusal of the value.
var errRateLimited = errors.New("refused by the application's rate limit")

// A page that lets this many requests in a row take this many times the sleep is
// left alone. Asking it everything would take longer than the run has.
const (
	dragRequests = 3
	dragSleeps   = 3
)

// New builds the injection family. The router registers it with a bare New and
// supplies the per run routes through security.Input.Routes.
func New() security.Family {
	return &family{
		client:       airgap.SameOriginClient(airgapSite, 30*time.Second, 5),
		sleep:        3 * time.Second,
		maxBody:      64 << 10,
		retryUnit:    time.Second,
		maxRetryWait: 10 * time.Second,
		// One proof of an uneven page takes about half a minute.
		lookAgainFor: 2 * time.Minute,
	}
}

func (f *family) Name() string               { return "injection" }
func (f *family) Surfaces() []change.Surface { return familySurfaces }
func (f *family) Checks() []change.Check     { return familyChecks }
func (f *family) Keys() []security.KeySpec   { return keys() }
func (f *family) Licensed() string           { return "" }

// Probe fuzzes each routed endpoint and returns the proven findings. A nil route
// slice is UNAVAILABLE, a blocked probe: no observed-route source was wired, and
// a family that could not reach an endpoint has proven nothing and must not read
// as a pass. An empty non-nil slice means the change touched no fuzzable
// endpoint, which is quiet rather than blocked.
func (f *family) Probe(ctx context.Context, in security.Input) ([]report.Finding, error) {
	routes := in.Routes()
	if routes == nil {
		return nil, fmt.Errorf(
			"the injection prober found no observed route source for this run, so it fuzzed nothing")
	}
	base := strings.TrimRight(in.Env.BaseURL, "/")
	if base == "" {
		return nil, fmt.Errorf("the injection prober has no base URL for the twin, so it fuzzed nothing")
	}

	catalog := vectors(f.sleep)
	// Dedup a proven class per endpoint: one finding per endpoint and class,
	// with the count of parameters it was proven on.
	type key struct {
		ref   string
		class report.PolicyKey
	}
	proven := map[key]*report.Finding{}
	var order []key
	// planned counts every comparison the catalog asks for, compared the ones
	// started, and limited the ones the application's rate limit would not let
	// the prober make. A comparison it could not make is not a pass, so whenever
	// one went unmade, through the limit or through the run's deadline, the probe
	// returns an error beside whatever it did prove, and the spine records that
	// the family did not complete.
	planned := 0
	for _, route := range routes {
		for range route.Params {
			for _, v := range catalog {
				if in.Policy.Level(v.class) != report.LevelIgnore && v.fits(route.Method) {
					planned++
				}
			}
		}
	}
	compared, limited := 0, 0
	// attacked is true once a value was sent that a firewall would refuse, and
	// answered once any application dealt with such a value itself, by an answer or
	// by a refusal of everything that is no number. Until then no such value can have
	// reached a query, whatever became of the harmless ones.
	attacked, answered := false, false
	plainAnswered := false
	// unclear holds each method, address and parameter that was too slow to judge, or
	// gave no answer, for a class that was not proven there another way. A flaw proven
	// for the GET of an address says nothing about its POST.
	unclear := map[string]bool{}
	// measured holds the times of the last proof that ended there for that reason.
	measured := map[string]string{}
	// secondLooks repeat, once each, the proofs that slow or uneven answers ended. A machine
	// is often busy for a moment only. They come after everything else, so that one
	// restless page does not use up the time of the other addresses. A second look can
	// prove a class and never clear it: a page that slept once and answers from a cache
	// after that looks quick now, and stays named as not tested.
	var secondLooks []func()
	var lookingSince time.Time
	spent := func() bool { return time.Since(lookingSince) >= f.lookAgainFor }

fuzz:
	for _, route := range routes {
		for _, param := range route.Params {
			dragging := 0     // requests in a row that took very long
			slowPage := false // a page that is slow whatever it is asked
			refused := refusals{words: map[int]bool{}, attacks: map[int]bool{}}
			ask := func(r request) (Response, error) {
				if dragging >= dragRequests {
					return Response{}, errTooSlow
				}
				start := time.Now()
				got, err := f.send(ctx, route, base, param+r.suffix, r.value)
				took := got.Latency
				if err != nil {
					took = time.Since(start)
				}
				if dragging++; took < dragSleeps*f.sleep || errors.Is(err, errRateLimited) {
					dragging = 0
				}
				attacked = attacked || r.attacks()
				if err == nil {
					refused.note(r, got)
				}
				if err == nil && got.answered() {
					answered = answered || r.attacks()
					plainAnswered = plainAnswered || !r.attacks()
				}
				return got, err
			}
			shown := map[report.PolicyKey]bool{}
			unsure := map[report.PolicyKey]bool{}
			var unjudged []vector // proofs by time that slow or uneven answers ended
			where := fmt.Sprintf("%s %s parameter %q", methodOf(route), route.Path, param)
			times := func(err error) {
				if uneven := (*unevenError)(nil); errors.As(err, &uneven) {
					measured[where] = uneven.Error()
				}
			}
			record := func(v vector, effect string) {
				shown[v.class] = true
				if delete(unsure, v.class); len(unsure) == 0 {
					delete(unclear, where)
				}
				k := key{ref: route.Path, class: v.class}
				fnd, exists := proven[k]
				if !exists {
					fnd = &report.Finding{
						Rule:   string(v.class),
						Level:  in.Policy.Level(v.class),
						Title:  titleFor(v.class),
						Detail: fmt.Sprintf("at %s parameter %q: %s", route.Path, param, effect),
						Fix:    fixFor(v.class),
						Count:  0,
						Where:  route.Path,
					}
					proven[k] = fnd
					order = append(order, k)
				}
				fnd.Count++
			}
			for _, v := range catalog {
				if in.Policy.Level(v.class) == report.LevelIgnore || !v.fits(route.Method) {
					continue
				}
				if shown[v.class] {
					// Proven on this parameter already, and once is enough.
					compared++
					continue
				}
				if ctx.Err() != nil {
					break fuzz
				}
				compared++
				ok, effect, err := false, "", errTooSlow
				if !v.timed || !slowPage {
					ok, effect, err = v.prove(ask)
				}
				slowPage = slowPage || errors.Is(err, errAlwaysSlow)
				if errors.Is(err, errRateLimited) {
					limited++
				}
				if err != nil && ctx.Err() != nil {
					// Stopped mid comparison, often while waiting out a limit.
					// This one was not made either.
					compared--
					break fuzz
				}
				if err != nil && !errors.Is(err, errRateLimited) {
					unsure[v.class] = true
					unclear[where] = true
					times(err)
					if v.timed && errors.Is(err, errTooSlow) {
						unjudged = append(unjudged, v)
					}
				}
				if err != nil || !ok {
					continue
				}
				record(v, effect)
			}
			if len(unjudged) > 0 {
				secondLooks = append(secondLooks, func() {
					for _, v := range unjudged {
						if ctx.Err() != nil || spent() {
							return
						}
						if shown[v.class] {
							continue
						}
						ok, effect, err := v.prove(ask)
						times(err)
						if errors.Is(err, errAlwaysSlow) {
							return
						}
						if err == nil && ok {
							record(v, effect)
						}
					}
				})
			}
			// One more request, only while nothing else shows that a value was dealt
			// with. An application can act on a number it accepts, so the number goes
			// only where the operators that match every record go.
			if !answered && refused.likeWords() && readsOnlyMethod(route.Method) {
				got, err := ask(request{value: harmlessNumber})
				answered = err == nil && got.answered()
			}
		}
	}

	lookingSince = time.Now()
	for _, look := range secondLooks {
		look()
	}

	incomplete := incompleteness(planned, compared, limited, ctx.Err())
	if len(unclear) > 0 {
		names := slices.Sorted(maps.Keys(unclear))
		more := ""
		if len(names) > 5 {
			names, more = names[:5], fmt.Sprintf(" and %d more", len(names)-5)
		}
		said := ""
		for _, name := range names {
			if measured[name] != "" {
				said += ". At " + name + " " + measured[name]
			}
		}
		slow := fmt.Errorf("the injection prober could not test %s%s: the answers were too slow or too uneven to judge, "+
			"or did not come, so injection there is not ruled out%s", strings.Join(names, ", "), more, said)
		if incomplete != nil {
			slow = fmt.Errorf("%w; %w", incomplete, slow)
		}
		incomplete = slow
	}
	if len(order) == 0 {
		if incomplete == nil && planned > 0 && !answered && (attacked || !plainAnswered) {
			incomplete = fmt.Errorf("the injection prober tried %d address(es) and got no answer it could judge: "+
				"each one refused every attack, or sent it to another page such as a sign-in page, "+
				"so injection was not tested", len(routes))
		}
		return nil, incomplete
	}
	sort.Slice(order, func(i, j int) bool {
		if order[i].ref != order[j].ref {
			return order[i].ref < order[j].ref
		}
		return order[i].class < order[j].class
	})
	out := make([]report.Finding, 0, len(order))
	for _, k := range order {
		out = append(out, *proven[k])
	}
	return out, incomplete
}

// incompleteness says which comparisons went unmade, or nil when every planned
// comparison was made. It names both causes because they call for different
// remedies: a rate limit is the application's pace, which a longer deadline
// buys, and a stopped run is the deadline itself.
func incompleteness(planned, compared, limited int, stopped error) error {
	if limited == 0 && compared == planned {
		return nil
	}
	var parts []string
	if limited > 0 {
		parts = append(parts, fmt.Sprintf(
			"the application's rate limit refused %d even after the prober waited as it was asked", limited))
	}
	if unstarted := planned - compared; unstarted > 0 {
		cause := "the run stopped"
		if stopped != nil {
			cause = "the run stopped (" + stopped.Error() + ")"
		}
		parts = append(parts, fmt.Sprintf("%s before the last %d were made", cause, unstarted))
	}
	return fmt.Errorf("the injection prober made %d of %d comparisons: %s, so those endpoints were not fuzzed",
		compared-limited, planned, strings.Join(parts, ", and "))
}

// methodOf is the method that a route is asked with.
func methodOf(route security.Route) string {
	if route.Method == "" {
		return http.MethodGet
	}
	return route.Method
}

// send issues one request with the parameter set to a value and returns the
// bounded response.
//
// A 429, or a 503 that says when to come back, refuses the RATE and not the
// value, so it is never handed to an oracle: the prober waits as long as it was
// told and asks again. Handing it over is how a static page behind the control
// plane's own limiter (20 a second, a burst of 120, per address) was read as a
// refusal the NoSQL payload had turned into an answer: the prober sends
// hundreds of requests from one address, spends the burst itself, and then the
// token that trickles back in lands between a control and its payload. Only the
// final attempt is timed, so a wait never reaches the latency oracles. The body is read up to maxBody so a large response never
// sits in memory, and neither the value nor the body ever reaches a finding.
func (f *family) send(ctx context.Context, route security.Route, base, param, value string) (Response, error) {
	method := methodOf(route)
	target, err := url.Parse(base + route.Path)
	if err != nil {
		return Response{}, err
	}
	q := target.Query()
	q.Set(param, value)
	target.RawQuery = q.Encode()

	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, target.String(), nil)
		if err != nil {
			return Response{}, err
		}
		start := time.Now()
		resp, err := f.client.Do(req)
		if err != nil {
			return Response{}, err
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, f.maxBody))
		resp.Body.Close()
		latency := time.Since(start)

		wait, limitedNow := f.rateLimitWait(resp.StatusCode, resp.Header.Get("Retry-After"))
		if !limitedNow {
			return Response{
				Status: resp.StatusCode, Body: string(body), Latency: latency,
				// Sent on to another application, which the client does not follow, or
				// to a page of this one without the value.
				Moved: (resp.StatusCode/100 == 3 && resp.Header.Get("Location") != "") ||
					resp.Request.URL.Query().Get(param) != value,
			}, nil
		}
		if attempt >= maxRateLimitRetries {
			return Response{}, errRateLimited
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return Response{}, ctx.Err()
		case <-timer.C:
		}
	}
}

// rateLimitWait reports whether a response refused the request's rate rather
// than its content, and how long to wait before asking again. A 429 always
// does. A 503 does only when it carries Retry-After, because a 503 with no
// such header is a server failing, which is the application's answer and not
// a request to slow down. The wait is the header's seconds, one second when it
// is absent or unreadable, and never longer than maxRetryWait.
func (f *family) rateLimitWait(status int, retryAfter string) (time.Duration, bool) {
	header := strings.TrimSpace(retryAfter)
	switch {
	case status == http.StatusTooManyRequests:
	case status == http.StatusServiceUnavailable && header != "":
	default:
		return 0, false
	}
	wait := f.retryUnit
	if secs, err := strconv.Atoi(header); err == nil && secs > 0 {
		wait = time.Duration(secs) * f.retryUnit
	} else if when, err := http.ParseTime(header); err == nil {
		if d := time.Until(when); d > 0 {
			wait = d
		}
	}
	if wait > f.maxRetryWait {
		wait = f.maxRetryWait
	}
	return wait, true
}

func titleFor(class report.PolicyKey) string {
	switch class {
	case RuleSQL:
		return "a value reached a SQL query unescaped"
	case RuleCommand:
		return "a value ran as a shell command"
	case RuleTemplate:
		return "a value was evaluated by a server side template"
	case RuleNoSQL:
		return "an operator was smuggled into a NoSQL query"
	case RulePathTraversal:
		return "a path escaped the application root"
	case RuleDynamicQuery:
		return "a value was reflected into a dynamic query"
	}
	return "an injection payload changed how the request was interpreted"
}

func fixFor(class report.PolicyKey) string {
	switch class {
	case RuleSQL, RuleDynamicQuery:
		return "Parameterise the query and allow list any column or order value; never concatenate a request value into SQL."
	case RuleCommand:
		return "Run the command through an argument vector with no shell, and reject a value carrying shell metacharacters."
	case RuleTemplate:
		return "Render user values as data, not as a template; never pass a request value to the template engine."
	case RuleNoSQL:
		return "Coerce a request value to the expected scalar type and reject an object where a scalar belongs, so an operator cannot be smuggled in."
	case RulePathTraversal:
		return "Resolve the path against the application root and reject any result outside it; never join a request value onto a filesystem path."
	}
	return "Treat the request value as data and validate it against the shape the endpoint expects."
}
