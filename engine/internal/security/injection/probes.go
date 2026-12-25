package injection

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/report"
)

// request is one value for the parameter under test. suffix goes after the
// parameter's name: a body parser reads name[$ne]=x as an object.
type request struct{ value, suffix string }

// asker sends one request to the endpoint under test.
type asker func(request) (Response, error)

// vector is one way to prove one class. prove sends what it needs and reports
// whether the value changed what ran, with a short phrase for the effect. The
// phrase never holds the body or the payload.
type vector struct {
	class report.PolicyKey
	prove func(ask asker) (ok bool, effect string, err error)
}

// timeUnits stands for the seconds to sleep in a payload below.
const timeUnits = "@"

// postgresSleeps are the values that make Postgres sleep, one for each kind of
// place a page puts a value in. Postgres checks the types of a whole query
// before it runs any of it, so a value has to be valid where it lands, and one
// value cannot be valid everywhere. pg_sleep returns nothing that can be
// compared, so it is called from the FROM of a small select that does.
//
// None of them writes by itself. A comparison that ends a quoted text is written as
// '1'<>' so that it is true whatever the page puts behind it.
var postgresSleeps = []string{
	// Inside quotes, as an extra condition. Postgres runs it once, before it
	// reads a row, so it works on an empty table too. The text in front has to be
	// valid for the column: a number, a date, a uuid.
	"1' AND (select 1 from pg_sleep(@))=1 AND '1'<>'",
	"now' AND (select 1 from pg_sleep(@))=1 AND '1'<>'",
	"00000000-0000-0000-0000-000000000000' AND (select 1 from pg_sleep(@))=1 AND '1'<>'",
	// Inside quotes, as a longer text. It works where a condition does not fit: in
	// a list, in a function, in brackets, in an INSERT.
	"1'||(select '' from pg_sleep(@))||'",
	// A number, with an extra condition.
	"1 AND (select 1 from pg_sleep(@))=1",
	// A number of its own: in a list, a LIMIT, an OFFSET or an ORDER BY.
	"(select 1 from pg_sleep(@))",
	// The direction of an ORDER BY.
	"asc,(select 1 from pg_sleep(@))",
	// A column name in double quotes. Every table has a column called ctid.
	`ctid",(select 1 from pg_sleep(@)),"ctid`,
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
		out = append(out, vector{RuleSQL, slept(sleep, payload,
			"an injected sleep moved the response time, so the value ran as SQL")})
	}
	for _, payload := range shellSleeps {
		out = append(out, vector{RuleCommand, slept(sleep, payload,
			"an injected shell sleep moved the response time, so the value ran as a command")})
	}
	for _, value := range templateValues {
		out = append(out, vector{RuleTemplate, contrast(benign, request{value: value}, assessTemplate)})
	}
	out = append(out,
		// An operator in JSON, for a page that decodes the value.
		vector{RuleNoSQL, contrast(benign, request{value: `{"$ne":null}`}, func(c, p Response) (bool, string) {
			if deniedThenAllowed(c, p) {
				return true, "an operator turned a refusal into an answer, so the value reached the query as an operator"
			}
			return grewFromEmpty(c, p), "an operator returned records the control value did not, so it changed the query filter"
		})},
		// An operator in the parameter's name, for a page whose parser makes an
		// object of it. "Equal" asks the same as the plain value and "not equal"
		// asks the opposite. Only a database that reads them as operators answers
		// the two differently.
		vector{RuleNoSQL, contrast(
			request{value: "af_control", suffix: "[$eq]"}, request{value: "af_control", suffix: "[$ne]"},
			func(equal, notEqual Response) (bool, string) {
				return deniedThenAllowed(equal, notEqual) || returnedMore(equal, notEqual),
					"an operator in the parameter's name changed the query filter"
			})},
	)
	for _, value := range traversalValues {
		out = append(out, vector{RulePathTraversal, contrast(benign, request{value: value}, assessTraversal)})
	}
	// An order parameter that reaches SQL: the same items in another sequence.
	return append(out, vector{
		RuleDynamicQuery,
		contrast(request{value: "id"}, request{value: "id desc"}, func(c, p Response) (bool, string) {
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
// sooner than the sleep did not sleep.
func slept(sleep time.Duration, payload, effect string) func(asker) (bool, string, error) {
	wait := func(d time.Duration) request {
		seconds := strconv.FormatFloat(d.Seconds(), 'f', -1, 64)
		return request{value: strings.ReplaceAll(payload, timeUnits, seconds)}
	}
	return func(ask asker) (bool, string, error) {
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
					return false, "", nil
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
				return first.min-idle < sleep*3/5 || second.min != 0 && second.min-idle < sleep*9/25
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
				for again := 0; round == 1 && again < 2; again++ {
					if busy, err := ask(wait(sleep)); err != nil || busy.Latency < sleep {
						return false, "", err
					}
				}
				return false, "", errTooSlow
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
}

// span is the shortest and the longest of some times.
type span struct{ min, max time.Duration }

func (s *span) add(d time.Duration) {
	if s.min == 0 || d < s.min {
		s.min = d
	}
	s.max = max(s.max, d)
}

// returnedMore reports whether the second answer holds clearly more than the
// first one, both being answers the page allowed.
func returnedMore(a, b Response) bool {
	return a.Status < http.StatusBadRequest && b.Status < http.StatusBadRequest && len(b.Body) >= len(a.Body)+32
}
