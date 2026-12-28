package injection

import (
	"errors"
	"fmt"
	"math/bits"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/report"
)

// request is one value for the parameter under test. suffix goes after the
// parameter's name: a body parser reads name[$ne]=x as an object.
type request struct{ value, suffix string }

// attacks reports whether the value looks like an attack to a firewall. The
// controls are plain words, and so is the direction of an ORDER BY.
func (r request) attacks() bool { return strings.ContainsAny(r.value, "'\"(<{$/") }

// asker sends one request to the endpoint under test.
type asker func(request) (Response, error)

// vector is one way to prove one class. prove sends what it needs and reports
// whether the value changed what ran, with a short phrase for the effect. The
// phrase never holds the body or the payload.
type vector struct {
	class report.PolicyKey
	prove func(ask asker) (ok bool, effect string, err error)
	// timed is a proof that a page slow by itself cannot give.
	timed bool
	// readsOnly is a value that matches every record where it works, so it goes to
	// no address that was asked with a method that can change or remove them.
	readsOnly bool
}

// fits reports whether the vector may be sent with a method.
func (v vector) fits(method string) bool {
	return !v.readsOnly || readsOnlyMethod(method)
}

// readsOnlyMethod reports whether a method asks for something and changes nothing.
func readsOnlyMethod(method string) bool {
	return method == "" || method == http.MethodGet || method == http.MethodHead
}

// harmlessNumber is a number that an application which asks for one accepts, and
// that no record has. It is the largest one that fits an int column. Many
// applications refuse a negative one.
const harmlessNumber = "2147483647"

// timeUnits stands for the seconds to sleep in a payload below.
const timeUnits = "@"

// sleepValue is a value that makes something sleep. readsOnly is as in vector.
type sleepValue struct {
	value     string
	readsOnly bool
}

// postgresSleeps are the values that make Postgres sleep, one for each kind of
// place a page puts a value in. Postgres checks the types of a whole query
// before it runs any of it, so a value has to be valid where it lands, and one
// value cannot be valid everywhere. pg_sleep returns nothing that can be
// compared, so it is called from the FROM of a small select that does.
//
// None of them writes by itself, and none of them picks a record, because the
// address may be one that changes or removes what it is asked for. A page that is
// safe often reads the number at the start and drops the rest, so no value starts
// with a number that a record could have. Where a page is unsafe and looks for the
// value, the condition is never true, and a comparison with null never is either.
//
// A page that excludes a value acts on every other record, whatever the value is:
// NOT (id = '@') with -1 is every record. No valid number avoids that.
//
// A comparison that ends a quoted text is written as '1'<>' so that Postgres
// reads the whole condition whatever the page puts behind it.
var postgresSleeps = []sleepValue{
	// Inside quotes, as an extra condition. Postgres runs it once, before it
	// reads a row, so it works on an empty table too. The text in front has to be
	// valid for the column: a number, a date, a uuid.
	{value: "-1' AND (select 1 from pg_sleep(@))=0 AND '1'<>'"},
	{value: "-infinity' AND (select 1 from pg_sleep(@))=0 AND '1'<>'"},
	{value: "ffffffff-ffff-ffff-ffff-ffffffffffff' AND (select 1 from pg_sleep(@))=0 AND '1'<>'"},
	// The same number, date and uuid beside another condition, as in (id = '@' OR
	// shared). Postgres skips what follows AND when no row has the value, and does
	// not skip what follows OR. Where the page excludes the value, as in id <> '@',
	// these match every record and Postgres skips the sleep, so they are for reading.
	// With another method such a place beside another condition goes untested.
	{value: "-1' OR (select 1 from pg_sleep(@))=0 OR 'af_control'='", readsOnly: true},
	{value: "-infinity' OR (select 1 from pg_sleep(@))=0 OR 'af_control'='", readsOnly: true},
	{value: "ffffffff-ffff-ffff-ffff-ffffffffffff' OR (select 1 from pg_sleep(@))=0 OR 'af_control'='", readsOnly: true},
	// Inside quotes, as a longer text. It works where a condition does not fit: in
	// a list, in a function, in brackets, in an INSERT.
	{value: "-1 af_control'||(select '' from pg_sleep(@))||'"},
	// A number, with an extra condition.
	{value: "-1 AND (select 1 from pg_sleep(@))=0"},
	// A number of its own: in a list, a LIMIT, an OFFSET or an ORDER BY. It is null,
	// counted from the one row of pg_sleep: Postgres skips a sleep whose result it
	// knows beforehand.
	{value: "(select nullif(count(*),1)::int from pg_sleep(@))"},
	// The direction of an ORDER BY.
	{value: "asc,(select 1 from pg_sleep(@))"},
	// A column name in double quotes. Every table has a column called ctid.
	{value: `ctid",(select 1 from pg_sleep(@)),"ctid`},
}

// shellSleeps make a shell sleep. A shell runs $(...) first, whatever stands
// before and after it, but not between single quotes, so the second one closes
// those and opens them again.
var shellSleeps = []string{
	"af_control$(sleep @)",
	"af_control'$(sleep @)'",
}

// templateValues are the ways template languages write an expression.
var templateValues = []string{
	"{{" + tmplExpr + "}}",
	"${" + tmplExpr + "}",
	"<%= " + tmplExpr + " %>",
	"#{" + tmplExpr + "}",
}

// traversalValues are paths out of the application's directory. Extra steps up
// stop at the root, so there are more than a real directory is deep.
var traversalValues = []string{
	strings.Repeat("../", 16) + "etc/passwd",
	strings.Repeat("..%2f", 16) + "etc%2fpasswd",
	"/etc/passwd",
}

// vectors is the payload catalog. The sleep is a parameter so that a test can
// use a short one. Production uses one long enough to stand out from the network.
func vectors(sleep time.Duration) []vector {
	benign := request{value: "af_control"}
	out := []vector{{
		// A broken text that makes the database complain about the query.
		class: RuleSQL,
		prove: contrast(benign, request{value: `af_control'"`}, func(c, p Response) (bool, string) {
			return !hasSQLError(c.Body) && hasSQLError(p.Body),
				"a database error surfaced the schema, so the value reached the query unescaped"
		}),
	}}
	for _, payload := range postgresSleeps {
		out = append(out, vector{class: RuleSQL, timed: true, readsOnly: payload.readsOnly, prove: slept(sleep, payload.value,
			"an injected sleep moved the response time, so the value ran as SQL")})
	}
	for _, payload := range shellSleeps {
		out = append(out, vector{class: RuleCommand, timed: true, prove: slept(sleep, payload,
			"an injected shell sleep moved the response time, so the value ran as a command")})
	}
	for _, value := range templateValues {
		out = append(out, vector{class: RuleTemplate, prove: contrast(benign, request{value: value}, assessTemplate)})
	}
	out = append(out,
		// An operator in JSON, for a page that decodes the value.
		vector{class: RuleNoSQL, prove: contrast(benign, request{value: `{"$ne":null}`}, func(c, p Response) (bool, string) {
			if deniedThenAllowed(c, p) {
				return true, "an operator turned a refusal into an answer, so the value reached the query as an operator"
			}
			return grewFromEmpty(c, p), "an operator returned records the control value did not, so it changed the query filter"
		})},
		// An operator in the parameter's name, for a page whose parser makes an
		// object of it. "Equal" asks for a record that does not exist and "not equal"
		// asks for all of them. Only a database that reads them as operators answers
		// the two differently.
		vector{class: RuleNoSQL, readsOnly: true, prove: func(ask asker) (bool, string, error) {
			// Each request has a value of its own, so that a page that is cached or
			// chosen by its address does not repeat one accident.
			named := func(operator string) func(int) request {
				return func(n int) request { return request{value: "af_control_" + strconv.Itoa(n), suffix: operator} }
			}
			ok, err := alwaysApart(ask, named("[$eq]"), named("[$ne]"), operatorRequests, func(equal, notEqual Response) bool {
				return deniedThenAllowed(equal, notEqual) || returnedMore(equal, notEqual)
			})
			return ok, "an operator in the parameter's name changed the query filter", err
		}},
	)
	for _, value := range traversalValues {
		out = append(out, vector{class: RulePathTraversal, prove: contrast(benign, request{value: value}, assessTraversal)})
	}
	// An order parameter that reaches SQL: the same items in another sequence.
	return append(out, vector{
		class: RuleDynamicQuery,
		prove: contrast(request{value: "id"}, request{value: "id desc"}, func(c, p Response) (bool, string) {
			return reordered(c.Body, p.Body),
				"an order parameter reflected into SQL changed the result order, so it reached the query unescaped"
		}),
	})
}

// contrast measures one payload against a control value.
//
// A difference is accepted only when it REPRODUCES with the order reversed:
// control then payload, and then payload then control again. A value that
// changed how the query was interpreted changes it every time, in either order.
// A difference that came from the clock does not survive the swap: a denial that
// was lifting or starting as the prober sent, a session refreshing, a limiter
// whose token arrived between two requests. The confirmation costs two requests
// only on a candidate finding, so a quiet endpoint pays nothing for it.
func contrast(control, payload request, assess func(control, payload Response) (bool, string)) func(asker) (bool, string, error) {
	return func(ask asker) (bool, string, error) {
		var got [4]Response
		for i, r := range []request{control, payload, payload, control} {
			var err error
			if got[i], err = ask(r); err != nil {
				return false, "", err
			}
			if i != 1 {
				continue
			}
			if ok, _ := assess(got[0], got[1]); !ok {
				return false, "", nil
			}
		}
		ok, effect := assess(got[3], got[2])
		return ok, effect, nil
	}
}

// How many requests alwaysApart sends before it believes a difference. A page
// that changes by itself puts every answer to one value above every answer to
// the other once in 2.7 million times with 24, and once in 12870 with 16. A
// page without a difference ends it after two.
const (
	operatorRequests = 24
	cutOffRequests   = 16
)

// alwaysApart reports whether every answer to one value differs from every
// answer to the other in the same direction.
//
// The order of the two is the Thue-Morse sequence, which repeats no pattern. A
// page that takes turns, or that grows or slows down with each request, does not
// keep in step with it.
func alwaysApart(ask asker, low, high func(n int) request, requests int, apart func(low, high Response) bool) (bool, error) {
	var lows, highs []Response
	for n := range requests {
		isHigh := bits.OnesCount(uint(n))%2 == 1
		value := low
		if isHigh {
			value = high
		}
		got, err := ask(value(n))
		if err != nil {
			return false, err
		}
		if isHigh {
			highs = append(highs, got)
			for _, l := range lows {
				if !apart(l, got) {
					return false, nil
				}
			}
			continue
		}
		lows = append(lows, got)
		for _, h := range highs {
			if !apart(got, h) {
				return false, nil
			}
		}
	}
	return true, nil
}

// errTooSlow is a page that was slow with and without a sleep, or that slept once
// and then did not, or whose sleeps were cut off, so nobody can say whether the
// value ran.
var errTooSlow = errors.New("too slow or too uneven to tell")

// errAlwaysSlow is an errTooSlow for which no other sleep would do better.
var errAlwaysSlow = fmt.Errorf("%w: each answer took as long as a sleep", errTooSlow)

// How often slept repeats before it reports. quietRounds is enough for a page
// whose sleeps last as long as they were told to. Every other page needs
// restlessRounds: a disk or a busy machine that stalls half of all answers puts
// four slow and four quick ones in the right order once in 256 times.
const (
	quietRounds    = 4
	restlessRounds = 10
)

// slept proves a class by time.
//
// The control is the same payload with a sleep of zero, so the two requests
// differ in nothing but the time they ask for. A slow page is slow for both.
// Sleeps of two different lengths alternate with zero. Each sleep has to take at
// least its own time, because a sleep never ends early, and each has to stand
// out from the slowest answer without one.
//
// The first request decides for almost every page: an answer that came back
// sooner than the sleep did not sleep, unless the page or its database ended it.
func slept(sleep time.Duration, payload, effect string) func(asker) (bool, string, error) {
	wait := func(d time.Duration) request {
		seconds := strconv.FormatFloat(d.Seconds(), 'f', -1, 64)
		return request{value: strings.ReplaceAll(payload, timeUnits, seconds)}
	}
	prove := func(ask asker) (bool, string, error) {
		var slowestIdle time.Duration
		var first, second span // the answers to each length
		stalled := false
		for round := 1; round <= restlessRounds; round++ {
			// The second length is the shorter one, so that a time limit of the page or
			// the database that let the first one pass does not cut off the second.
			d, same := sleep, &first
			if round%2 == 0 {
				d, same = sleep*3/5, &second
			}
			busy, err := ask(wait(d))
			if err != nil {
				return false, "", err
			}
			if busy.Latency < d {
				if round == 1 {
					return false, "", cutOff(ask, wait, sleep, busy)
				}
				// It slept before, or was slow before. A cache or a time limit can end
				// a sleep early, so this is not known, and must not read as clean.
				return false, "", errTooSlow
			}
			idle, err := ask(wait(0))
			if err != nil {
				return false, "", err
			}
			same.add(busy.Latency)
			tooSlow := func(idle time.Duration) bool {
				return first.min-idle < sleep*3/5 || second.some && second.min-idle < sleep*9/25
			}
			// One harmless answer in the whole proof may stall, as a page that writes
			// to a busy disk does. It is asked again, and the proof is then a long one.
			if tooSlow(idle.Latency) && !stalled {
				stalled = true
				if idle, err = ask(wait(0)); err != nil {
					return false, "", err
				}
			}
			slowestIdle = max(slowestIdle, idle.Latency)
			if tooSlow(slowestIdle) {
				// The value may have slept and the page may only be slow. In the first
				// round one answer sooner than the sleep still proves that nothing slept.
				if round > 1 {
					return false, "", errTooSlow
				}
				for range 2 {
					if busy, err := ask(wait(sleep)); err != nil || busy.Latency < sleep {
						return false, "", err
					}
				}
				return false, "", errAlwaysSlow
			}
			// A query that holds the value twice sleeps twice as long each time, so
			// the two lengths are compared with each other and not with the clock.
			// A page that is slow by itself adds the same time to both and does not
			// pass.
			steady := first.max-first.min <= sleep/10 && second.max-second.min <= sleep/10 &&
				(first.min*3/5-second.min).Abs() <= sleep/10
			if round == quietRounds && steady && !stalled {
				break
			}
		}
		// The longer sleep has to take longer. A page that is slow on every other
		// request keeps every other rule.
		if first.min-second.min <= sleep/10 {
			return false, "", errTooSlow
		}
		return true, effect, nil
	}
	return func(ask asker) (bool, string, error) {
		// What was measured goes with the reason, so that a reader can tell a slow
		// machine from a page with a time limit.
		var idle, busy span
		harmless := wait(0)
		ok, effect, err := prove(func(r request) (Response, error) {
			got, err := ask(r)
			if err != nil {
				return got, err
			}
			if r == harmless {
				idle.add(got.Latency)
			} else {
				busy.add(got.Latency)
			}
			return got, nil
		})
		if errors.Is(err, errTooSlow) && busy.some {
			err = &unevenError{idle: idle, busy: busy, asked: sleep, cause: err}
		}
		return ok, effect, err
	}
}

// unevenError is an errTooSlow with the times that led to it.
type unevenError struct {
	idle, busy span
	asked      time.Duration
	cause      error
}

func (e *unevenError) Error() string {
	harmless := "no harmless value was answered"
	if e.idle.some {
		harmless = "harmless values took " + e.idle.String()
	}
	return fmt.Sprintf("%s, values that ask for a sleep of %s or %s took %s",
		harmless, short(e.asked), short(e.asked*3/5), e.busy)
}

func (e *unevenError) Unwrap() error { return e.cause }

// short writes a time to the millisecond.
func short(d time.Duration) string { return d.Round(time.Millisecond).String() }

func (s span) String() string {
	if short(s.min) == short(s.max) {
		return short(s.min)
	}
	return short(s.min) + " to " + short(s.max)
}

// cutOff looks at an answer that came sooner than its sleep. It returns
// errTooSlow when a sleep takes longer than none each time, as it does where a
// time limit ends the query, and nil when nothing slept.
func cutOff(ask asker, wait func(time.Duration) request, sleep time.Duration, busy Response) error {
	apart := func(idle, busy Response) bool { return busy.Latency-idle.Latency >= sleep/20 }
	if !apart(Response{}, busy) {
		return nil
	}
	idle, err := ask(wait(0))
	if err != nil || !apart(idle, busy) {
		return err
	}
	of := func(d time.Duration) func(int) request { return func(int) request { return wait(d) } }
	ended, err := alwaysApart(ask, of(0), of(sleep), cutOffRequests, apart)
	if err == nil && ended {
		return errTooSlow
	}
	return err
}

// span is the shortest and the longest of some times. A time of 0 is one of them: the
// clock of Windows is coarse, and a quick answer often measures nothing there.
type span struct {
	min, max time.Duration
	some     bool
}

func (s *span) add(d time.Duration) {
	if !s.some || d < s.min {
		s.min = d
	}
	s.max, s.some = max(s.max, d), true
}

// returnedMore reports whether the second answer holds clearly more than the
// first one, both being answers the page allowed.
func returnedMore(a, b Response) bool {
	return a.Status < http.StatusBadRequest && b.Status < http.StatusBadRequest && len(b.Body) >= len(a.Body)+32
}
