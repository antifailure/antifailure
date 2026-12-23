package servicehealth

import (
	"encoding/json"
	"regexp"
	"strings"
)

// What counts as a crash in a log.
//
// Every pattern here is a sentence that a runtime or a web framework writes
// when nothing in the application handled the failure. Ordinary text that says
// error or panic is not one, and neither is a bare Python traceback, because
// people log exceptions they have handled in that form.

var (
	leader = regexp.MustCompile(`^(?:\[?\d{2,4}[-/]\d{2}[-/]\d{2,4}[T ]?[\d:.,]*(?:Z| ?[+-]\d{2}:?\d{2}| UTC)?\]?\s*)`)

	goPanic   = regexp.MustCompile(`(?i)\bpanic\b|^fatal error: `)
	goRoutine = regexp.MustCompile(`^goroutine \d+ (?:gp=\S+ m=\S+ (?:mp=\S+ )?)?\[`)

	crashes = []*regexp.Regexp{
		regexp.MustCompile(`http: panic serving `),
		regexp.MustCompile(`\[Recovery\].*panic recovered`),
		regexp.MustCompile(`^thread '.*' (?:\(\d+\) )?panicked at `),
		regexp.MustCompile(`^(?:⨯ |\(node:\d+\) |\[)?(?:UnhandledPromiseRejection|unhandledRejection|uncaughtException)(?:Warning)?[:\]]`),
		regexp.MustCompile(`^⨯ \w*Error: `),
		regexp.MustCompile(`Exception in ASGI application`),
		regexp.MustCompile(`\bException on /\S* \[[A-Z]+\]`),
		regexp.MustCompile(`\[ERROR\] Error handling request `),
		regexp.MustCompile(`^(?:\[?ERROR\]?:?\s+)?Internal Server Error: /`),
		regexp.MustCompile(`Task exception was never retrieved`),
		regexp.MustCompile(`^Exception in thread \S`),
		regexp.MustCompile(`\bTask \S+\[\S+\] raised unexpected: `),
		regexp.MustCompile(`Servlet\.service\(\) for servlet .* threw exception`),
		regexp.MustCompile(`^Unhandled exception\. `),
		regexp.MustCompile(`An unhandled exception has occurred while executing the request`),
		regexp.MustCompile(`PHP Fatal error:  `),
		regexp.MustCompile(`terminated with exception \(report_on_exception`),
	}
	// hangUp is a visitor who went away, which frameworks log as an exception.
	hangUp = regexp.MustCompile(`(?i)Error: aborted\b|ECONNRESET|EPIPE|broken pipe|ClientAbort`)

	// fatalWord is FATAL standing where a logger puts the level: first on the
	// line, or after a time and tokens such as a process number. A sentence like
	// "0 FATAL errors" and a quoted "connection failed: FATAL: ..." are neither.
	fatalWord = regexp.MustCompile(`^(?:\[FATAL\]|FATAL:|` +
		`(?:F,\s+)?\[?\d{2,4}[-:/]\d{2}\S*\s+(?:\S*[\d\[\]|]\S*\s+){0,5}\[?FATAL\]?:?(?:\s|$))(.*)$`)
	// postgresFatal is how a Postgres server refuses a client, with two spaces.
	postgresFatal = regexp.MustCompile(`FATAL:  `)
	fatalLogfmt   = regexp.MustCompile(`^(?:[\w.]+=(?:"(?:[^"\\]|\\.)*"|\S+)\s+)*level="?(?:fatal|panic)"?(?:\s|$)`)
	railsID       = regexp.MustCompile(`^(?:\s|--|:|\[[^\]]*\])*`)
	// Rails answers these with a 4xx and logs them as fatal.
	railsRefusal = regexp.MustCompile(`RoutingError|RecordNotFound|ParameterMissing|InvalidAuthenticityToken|BadRequest|UnknownFormat|UnknownHttpMethod|InvalidParameterError`)
	railsTrace   = regexp.MustCompile(`^\S+:\d+:in `)
)

// scanner reads one log line by line and says which lines are a crash.
type scanner struct {
	// held is a line that says panic. Go prints the goroutine a line or two
	// below it, and without that the word is only a word.
	held string
	left int
}

// next says whether this line completes a crash, and which line names it. line is
// what the service wrote and is only looked at. kept is the same line redacted,
// and is all that is ever handed on.
func (s *scanner) next(line, kept string) (string, bool) {
	body := leader.ReplaceAllString(line, "")
	body = strings.TrimLeft(body, " \t")
	if s.left > 0 && goRoutine.MatchString(body) {
		found := s.held
		s.held, s.left = "", 0
		return found, true
	}
	if s.left > 0 {
		s.left--
	}
	if crashed(line, body) {
		// Its own trace follows and belongs to it.
		s.held, s.left = "", 0
		return kept, true
	}
	if goPanic.MatchString(body) && !strings.HasPrefix(body, "goroutine ") {
		s.held, s.left = kept, 6
	}
	return "", false
}

func crashed(line, body string) bool {
	if strings.HasPrefix(body, "{") {
		return fatalObject(body)
	}
	for _, re := range crashes {
		if re.MatchString(body) {
			return !hangUp.MatchString(body)
		}
	}
	if fatalLogfmt.MatchString(body) {
		return true
	}
	m := fatalWord.FindStringSubmatch(line)
	if m == nil || postgresFatal.MatchString(line) {
		return false
	}
	said := railsID.ReplaceAllString(m[1], "")
	return said != "" && !railsRefusal.MatchString(said) && !railsTrace.MatchString(said)
}

// fatalObject reads a line a structured logger wrote.
func fatalObject(body string) bool {
	var fields map[string]any
	if json.Unmarshal([]byte(body), &fields) != nil {
		return false
	}
	for _, key := range []string{"level", "severity", "lvl"} {
		switch v := fields[key].(type) {
		case string:
			if l := strings.ToLower(v); l == "fatal" || l == "panic" {
				return true
			}
		case float64:
			// pino writes its levels as numbers.
			if v == 60 {
				return true
			}
		}
	}
	return false
}

// changing is what differs between two runs of the same code: an address, a
// time, and every word with a digit in it, such as an id, a port or a pointer.
// A word in quotes is kept, because it is often all that tells two crashes
// apart: "reading 'map'" and "reading 'length'".
var changing = regexp.MustCompile(`\S+@\S+|[\w-]*\d[\w-]*`)

// signature is what makes two crashes the same one. It is compared with the base
// branch, so it must hold what went wrong and nothing that moves between runs.
func signature(line string) string {
	body := strings.TrimLeft(leader.ReplaceAllString(line, ""), " \t")
	if said := objectSays(body); said != "" {
		body = said
	}
	body = strings.ToLower(changing.ReplaceAllString(body, "#"))
	return cut(strings.Join(strings.Fields(body), " "), 300)
}

// objectSays is what a structured line says went wrong. The other fields, such
// as the request it happened in, are different every time.
func objectSays(body string) string {
	var fields map[string]any
	if !strings.HasPrefix(body, "{") || json.Unmarshal([]byte(body), &fields) != nil {
		return ""
	}
	var said []string
	for _, key := range []string{"msg", "message", "event", "err", "error", "exception", "reason", "name", "type", "code"} {
		switch v := fields[key].(type) {
		case string:
			said = append(said, v)
		case map[string]any:
			for _, inner := range []string{"name", "type", "class", "code", "message", "msg"} {
				if text, ok := v[inner].(string); ok {
					said = append(said, text)
				}
			}
		}
	}
	return strings.Join(said, " | ")
}

var (
	// named is a line that starts with the type of an error, which is how most
	// languages print the one that ended the program.
	named = regexp.MustCompile(`^(?:Uncaught |Caused by: |\[)?[\w.:$]*(?:Error|Exception|Panic)\b`)
	// wrong is a line that says that something went wrong, in ordinary words.
	wrong = regexp.MustCompile(`(?i)error|exception|panic|fatal|fail|cannot|can't|could not|unable|refused|denied|time(?:d )?out|undefined|not found|missing|lost`)
)

// reason is the line that says why a service ended, or nothing when no line
// does. The last one wins, because a cause is printed after what it caused.
func reason(tail []string) string {
	for _, re := range []*regexp.Regexp{named, wrong} {
		for i := len(tail) - 1; i >= 0; i-- {
			if re.MatchString(strings.TrimLeft(leader.ReplaceAllString(tail[i], ""), " \t")) {
				return tail[i]
			}
		}
	}
	return ""
}

func cut(s string, most int) string {
	r := []rune(s)
	if len(r) <= most {
		return s
	}
	return string(r[:most-1]) + "…"
}
