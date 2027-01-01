// Package redact removes credentials from anything the engine writes.
//
// The design rule is that redaction happens at the writer, not at the call
// site. A log line, an event, an artifact, and a screenshot caption all pass
// through the same Redactor on their way out, so forgetting to redact at one
// of the hundreds of places that produce text cannot leak anything. That is
// the difference between a control and a convention.
//
// Two kinds of rule run over every byte:
//
//   - Pattern rules match credential shapes that are recognisable without
//     knowing the value: provider key prefixes, PEM blocks, bearer tokens,
//     JSON Web Token shapes, and passwords inside connection strings.
//   - Exact rules match values the engine actually loaded. The secrets
//     subsystem registers each one the moment it is read, in plain, base64,
//     percent encoded and JSON string forms, because a value that survives a
//     round trip through an HTTP client, a container environment or a JSON
//     encoder often arrives encoded.
//
// The redactor never logs what it redacted. Reporting "redacted a Stripe live
// key" tells an attacker reading the log which line was interesting.
package redact

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

// Marker replaces a matched secret.
const Marker = "[redacted]"

// minExactLength is the shortest value that may be registered as an exact
// secret. Below this, a real credential is indistinguishable from a common
// substring, and registering "abc" would turn every log line containing "abc"
// into noise. Values shorter than this are ignored by Register, which returns
// false so that the caller can decide whether that is a problem.
const minExactLength = 12

// maxLineLength bounds the work done on any single line. A pathological line,
// for example a base64 encoded image on one line, is processed up to this
// length and then truncated with a marker, so that a hostile input cannot turn
// logging into a denial of service.
const maxLineLength = 1 << 20 // 1 MiB

// carryLimit is how many bytes the streaming redactor holds back across a read
// boundary so that a secret split across two reads is still matched. It is
// sized for a PEM block header plus a generous key line.
const carryLimit = 4096

// Truncated is appended when a line exceeds maxLineLength.
const Truncated = "[truncated]"

// maxPasses bounds how many times the rule set is applied to one line. Each
// pass runs only when the previous one changed the line, and the marker
// matches no rule, so real inputs converge in one or two passes. The cap
// exists so that a custom rule whose replacement re-triggers itself degrades
// into a slightly slower line rather than a hung process.
const maxPasses = 8

// Rule is one named pattern.
type Rule struct {
	// Name identifies the rule for tests and documentation. It is never
	// written to output.
	Name string
	// Pattern matches the credential shape.
	Pattern *regexp.Regexp
	// Group is the submatch index to replace. Zero replaces the whole match.
	// A rule that must preserve surrounding context, for example the user and
	// host of a connection string, replaces only the group holding the secret.
	Group int
	// Require is a set of lowercase ASCII literals, any one of which must
	// appear in the line before the pattern is run.
	//
	// This is a prefilter, not a matcher. Redaction runs on every log line and
	// every event the engine emits, and the proxy emits one per request, so
	// the cost of the no-match case is the cost that matters. A substring
	// search is roughly two orders of magnitude cheaper than a regexp scan, so
	// checking "does this line contain the four bytes akia" before running the
	// AWS pattern turns twenty scans of an ordinary line into zero.
	//
	// An empty Require means the pattern always runs.
	Require []string
}

// secretKeywords are the words that name a credential in a key, such as
// db_password or access_token. They are the secret-assignment rule's Require
// list, and the key test in applyGroupRejectingKeys reads the same list.
var secretKeywords = []string{"secret", "passwd", "password", "token", "apikey", "api_key", "api-key",
	"access_key", "access-key", "private_key", "private-key", "credential", "client_id", "client-id"}

// DefaultRules returns the built in pattern rules.
//
// The list is deliberately conservative about what it treats as a credential
// shape. A rule that also matches a UUID, a Git object hash, or a base64
// encoded image would redact so much ordinary output that operators would turn
// redaction off, which is a far worse outcome than a missed exotic format. The
// exact value rules are what catch the credentials no pattern anticipates.
func DefaultRules() []Rule {
	return []Rule{
		// Private key material, including the body, which spans lines.
		{Name: "pem-block", Require: []string{"-----begin"}, Pattern: regexp.MustCompile(
			`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)},
		{Name: "pem-header-only", Require: []string{"-----begin"}, Pattern: regexp.MustCompile(
			`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)},

		// Stripe. Live and test, secret, restricted, and publishable.
		{Name: "stripe-key", Require: []string{"sk_live_", "sk_test_", "rk_live_", "rk_test_", "pk_live_", "pk_test_"},
			Pattern: regexp.MustCompile(`\b(?:sk|rk|pk)_(?:live|test)_[A-Za-z0-9]{10,247}`)},
		{Name: "stripe-webhook-secret", Require: []string{"whsec_"},
			Pattern: regexp.MustCompile(`\bwhsec_[A-Za-z0-9]{16,}`)},

		// GitHub personal access, OAuth, app, refresh, and server tokens.
		{Name: "github-token", Require: []string{"ghp_", "gho_", "ghu_", "ghs_", "ghr_"},
			Pattern: regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{16,}`)},
		{Name: "github-fine-grained", Require: []string{"github_pat_"},
			Pattern: regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}`)},

		// Amazon Web Services.
		{Name: "aws-access-key-id", Require: []string{"akia", "asia", "abia", "acca"},
			Pattern: regexp.MustCompile(`\b(?:AKIA|ASIA|ABIA|ACCA)[0-9A-Z]{16}\b`)},

		// Other providers with a recognisable prefix.
		{Name: "slack-token", Require: []string{"xox"},
			Pattern: regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]{10,}`)},
		{Name: "sendgrid-key", Require: []string{"sg."},
			Pattern: regexp.MustCompile(`\bSG\.[A-Za-z0-9_-]{16,}\.[A-Za-z0-9_-]{16,}`)},
		{Name: "anthropic-key", Require: []string{"sk-ant-"},
			Pattern: regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{20,}`)},
		{Name: "openai-key", Require: []string{"sk-"},
			Pattern: regexp.MustCompile(`\bsk-(?:proj-|svcacct-)?[A-Za-z0-9_-]{20,}`)},
		{Name: "google-api-key", Require: []string{"aiza"},
			Pattern: regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`)},
		{Name: "twilio-sid", Require: []string{"ac"},
			Pattern: regexp.MustCompile(`\bAC[0-9a-fA-F]{32}\b`)},
		{Name: "supabase-service-key", Require: []string{"sbp_"},
			Pattern: regexp.MustCompile(`\bsbp_[0-9a-f]{40,}`)},
		{Name: "neon-key", Require: []string{"napi_"},
			Pattern: regexp.MustCompile(`\bnapi_[a-z0-9]{20,}`)},
		{Name: "npm-token", Require: []string{"npm_"},
			Pattern: regexp.MustCompile(`\bnpm_[A-Za-z0-9]{36}\b`)},
		{Name: "doppler-token", Require: []string{"dp.pt.", "dp.st.", "dp.sa.", "dp.ct."},
			Pattern: regexp.MustCompile(`\bdp\.(?:pt|st|sa|ct)\.[A-Za-z0-9]{20,}`)},

		// JSON Web Tokens. Three base64url segments with a JSON header start.
		{Name: "jwt", Require: []string{"eyj"}, Pattern: regexp.MustCompile(
			`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`)},

		// Authorization headers of every scheme, and the common API key headers.
		// Group 1 is the credential; the scheme is kept so the log still says
		// what kind of authentication was attempted.
		{Name: "authorization-header", Group: 1, Require: []string{"authorization"},
			Pattern: regexp.MustCompile(
				`(?i)\bauthorization\s*[:=]\s*(?:"|')?(?:bearer|basic|token|digest)\s+([^\s"',;]{8,})`)},
		{Name: "api-key-header", Group: 1,
			Require: []string{"api-key", "api_key", "apikey", "auth-token", "auth_token", "private-token", "private_token"},
			Pattern: regexp.MustCompile(
				`(?i)\b(?:x-api-key|x-auth-token|api[_-]?key|private[_-]?token)\s*[:=]\s*(?:"|')?([^\s"',;]{8,})`)},

		// Passwords inside connection strings. Group 1 is the password only, so
		// the scheme, user, host, and database stay readable, which is what an
		// operator actually needs from the line.
		{Name: "url-password", Group: 1, Require: []string{"://"}, Pattern: regexp.MustCompile(
			`\b[a-zA-Z][a-zA-Z0-9+.-]*://[^\s:/@]+:([^\s@/]+)@`)},
		{Name: "libpq-password", Group: 1, Require: []string{"password"}, Pattern: regexp.MustCompile(
			`(?i)\bpassword\s*=\s*([^\s;'"]{4,})`)},

		// Generic assignment of something named like a secret. Group 1 is the
		// value.
		//
		// The key half allows word character neighbours on both sides, because
		// the names that actually appear are access_token, refreshToken,
		// STRIPE_SECRET_KEY, and db_password, not the bare word. A \b anchored
		// pattern misses every one of them, since an underscore is a word
		// character and so there is no boundary inside access_token.
		//
		// The value half is bounded to twelve or more credential characters,
		// which is what keeps prose out: "password policy = strict" has a six
		// character value and is left alone, and "the password is required"
		// has no assignment at all.
		{Name: "secret-assignment", Group: 1,
			Require: secretKeywords,
			Pattern: regexp.MustCompile(
				`(?i)[A-Za-z0-9_.-]*(?:secret|passwd|password|token|apikey|api[_-]key|` +
					`access[_-]key|private[_-]key|credential|client[_-]id)[A-Za-z0-9_.-]*` +
					`["']?\s*[:=]\s*["']?([A-Za-z0-9/+_.=~-]{12,})`)},
	}
}

// Redactor applies pattern and exact rules to text.
//
// A Redactor is safe for concurrent use. Registering a secret while other
// goroutines are redacting is expected: the secrets subsystem registers as it
// loads, which happens while the engine is already logging.
type Redactor struct {
	rules []Rule
	// ruleFilter matches every Require literal of every rule in one pass. The
	// literal at index i belongs to the rule at ruleOfLit[i].
	ruleFilter *matcher
	ruleOfLit  []int
	// alwaysRun holds the indexes of rules that declare no Require literal.
	alwaysRun []int

	// exact holds the registered secrets and the matcher that finds them, as
	// one immutable value behind one pointer.
	//
	// The two must be swapped together. Holding them in two atomics would let
	// a reader pair a freshly stored matcher, whose literal indexes refer to
	// the new slice, with the previous slice, and index past its end. Keeping
	// them in a single struct makes that impossible by construction rather
	// than by a bounds check that hides the race.
	//
	// The value is copy on write: Register builds a whole new exactSet and
	// stores it, so a reader never observes one being sorted or appended to.
	// Redaction runs on every line the engine writes, so the read path takes
	// no lock at all.
	exact atomic.Pointer[exactSet]

	// words are the values that RegisterWord knows, longest first.
	words atomic.Pointer[[]string]

	mu sync.Mutex
	// seen deduplicates registrations, which happen repeatedly as the same
	// credential is resolved for several services.
	seen map[string]struct{}
}

// exactSet pairs registered secret values with the matcher built over them.
// The two are always swapped together; see Redactor.exact.
type exactSet struct {
	// values are the registered secrets, longest first, so that a longer
	// secret containing a shorter one is replaced whole rather than leaving a
	// fragment behind.
	values []string
	// filter finds which of values appear in a line, in one pass.
	filter *matcher
}

// New returns a Redactor with the default pattern rules.
func New() *Redactor {
	return NewWithRules(DefaultRules())
}

// NewWithRules returns a Redactor with the given pattern rules. Tests use it
// to isolate one rule; production uses New.
func NewWithRules(rules []Rule) *Redactor {
	r := &Redactor{rules: rules, seen: make(map[string]struct{})}
	var lits []string
	for i, rule := range rules {
		if len(rule.Require) == 0 {
			r.alwaysRun = append(r.alwaysRun, i)
			continue
		}
		for _, l := range rule.Require {
			lits = append(lits, l)
			r.ruleOfLit = append(r.ruleOfLit, i)
		}
	}
	r.ruleFilter = newMatcher(lits, true)
	r.exact.Store(&exactSet{filter: newMatcher(nil, false)})
	return r
}

// Register adds a secret value to be replaced wherever it appears, in plain,
// base64 standard, base64 URL, percent encoded, and JSON string forms.
//
// It reports whether the value was long enough to register. A shorter value is
// ignored rather than registered, because a short exact match produces false
// positives at a rate that makes output useless.
func (r *Redactor) Register(secret string) bool {
	if len(secret) < minExactLength {
		return false
	}
	forms := []string{
		secret,
		base64.StdEncoding.EncodeToString([]byte(secret)),
		base64.RawStdEncoding.EncodeToString([]byte(secret)),
		base64.URLEncoding.EncodeToString([]byte(secret)),
		base64.RawURLEncoding.EncodeToString([]byte(secret)),
		url.QueryEscape(secret),
		url.PathEscape(secret),
	}
	forms = append(forms, jsonStringForms(secret)...)
	forms = append(forms, lineForms(secret)...)
	if plain := Plain(secret); !strings.ContainsAny(secret, "\r\n") && len(plain) >= minExactLength {
		// A log line is made plain before it is redacted.
		forms = append(forms, plain)
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	added := false
	next := append([]string(nil), r.loadExact().values...)
	// Every encoding above is length preserving or longer than its input, so a
	// form derived from a value that passed the minExactLength check above
	// cannot fall below it. The plain spelling is shorter and has its own check.
	for _, f := range forms {
		if _, ok := r.seen[f]; ok {
			continue
		}
		r.seen[f] = struct{}{}
		next = append(next, f)
		added = true
	}
	if !added {
		return true
	}
	// Longest first so that a secret that is a prefix of another does not leave
	// the remainder visible.
	sort.SliceStable(next, func(i, j int) bool {
		return len(next[i]) > len(next[j])
	})
	r.exact.Store(&exactSet{values: next, filter: newMatcher(next, false)})
	return true
}

// minWordLength is the shortest value that RegisterWord takes. A shorter one is as often
// an ordinary word, such as test.
const minWordLength = 8

// RegisterWord adds a value that is too short for Register. Only Mark looks for it, and
// only where it stands as a whole word. It reports whether the value was long enough.
func (r *Redactor) RegisterWord(secret string) bool {
	if len(secret) < minWordLength {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var next []string
	if known := r.words.Load(); known != nil {
		next = append(next, *known...)
	}
	for _, w := range next {
		if w == secret {
			return true
		}
	}
	next = append(next, secret)
	sort.SliceStable(next, func(i, j int) bool { return len(next[i]) > len(next[j]) })
	r.words.Store(&next)
	return true
}

// isWord says that a letter, a digit or an underscore stands at a place in a text.
func isWord(s string, at int) bool {
	return at >= 0 && at < len(s) && (s[at] == '_' || s[at] >= '0' && s[at] <= '9' || s[at] >= 'a' && s[at] <= 'z' || s[at] >= 'A' && s[at] <= 'Z')
}

var libpqPassword = regexp.MustCompile(`(?i)(?:^|\s)password\s*=\s*(?:'((?:[^'\\]|\\.)*)'|(\S+))`)

// PasswordsIn returns the password a connection string holds, as it is written
// there and as it reads when it is decoded.
func PasswordsIn(value string) []string {
	var out []string
	if u, err := url.Parse(value); err == nil && u.User != nil {
		if p, ok := u.User.Password(); ok {
			out = append(out, p)
		}
	}
	if _, rest, ok := strings.Cut(value, "://"); ok {
		if at := strings.LastIndex(strings.SplitN(rest, "/", 2)[0], "@"); at >= 0 {
			if _, p, ok := strings.Cut(rest[:at], ":"); ok {
				out = append(out, p)
			}
		}
	}
	if m := libpqPassword.FindStringSubmatch(value); m != nil {
		out = append(out, m[1]+m[2])
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// escaped is a sign written as an escape: \n, \x0a, \u000a, \U0000000a, \012 or %0A, also
// with the percent sign itself escaped.
var escaped = regexp.MustCompile(`(?:\\(?:[A-Za-z0-9]|x[0-9A-Fa-f]{2}|u[0-9A-Fa-f]{4}|U[0-9A-Fa-f]{8}|[0-7]{2,3})|%(?:25){0,2}[0-9A-Fa-f]{2})$`)

// EndsInEscape says that a text ends in an escape sign. Its last letter is no part of the
// word behind it: "\nrosebud" has the word rosebud. In a path such as C:\new nobody can
// tell, and there the answer is yes too.
func EndsInEscape(s string) bool {
	const longest = len(`\U0000000a`)
	return escaped.MatchString(s[max(0, len(s)-longest):])
}

// markWords is Mark for the values that stand as whole words.
func (r *Redactor) markWords(s string, put putter) string {
	words := r.words.Load()
	if words == nil {
		return s
	}
	for _, w := range *words {
		var b strings.Builder
		last := 0
		for at := 0; ; {
			i := strings.Index(s[at:], w)
			if i < 0 {
				break
			}
			from, to := at+i, at+i+len(w)
			if (isWord(s, from-1) && isWord(s, from) && !EndsInEscape(s[:from])) || (isWord(s, to-1) && isWord(s, to)) {
				at = from + 1
				continue
			}
			b.WriteString(s[last:from] + put("", s, from, to))
			last, at = to, to
		}
		b.WriteString(s[last:])
		s = b.String()
	}
	return s
}

// jsonStringForms returns secret as it reads inside a JSON string, without the
// surrounding quotes, in both spellings encoding/json writes: the default,
// which also rewrites an ampersand and an angle bracket, and the one an
// encoder writes with HTML escaping turned off.
//
// The event sinks and the telemetry spool encode an event first and redact
// the encoded line second. A password holding an ampersand, a quote or a
// backslash is in that line as \u0026, \" or \\, so the plain form never
// matched it and the value went to the log file whole. A value ending in a
// backslash was replaced, but the plain form took the first half of its \\
// and left the second to escape whatever followed, so the line was no longer
// JSON and the readers of the log and the spool skipped the event. A spelling
// that differs from the plain form is longer than it, and Register replaces
// the longest first.
//
// For a value the encoder writes unchanged, which is the common credential,
// both spellings are the plain form, and Register's duplicate check drops
// them.
func jsonStringForms(secret string) []string {
	out := make([]string, 0, 2)
	for _, escapeHTML := range []bool{true, false} {
		var b strings.Builder
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(escapeHTML)
		if err := enc.Encode(secret); err != nil {
			continue
		}
		quoted := strings.TrimSuffix(b.String(), "\n")
		if len(quoted) < 2 {
			continue
		}
		out = append(out, quoted[1:len(quoted)-1])
	}
	return out
}

// minLineLength is the shortest line of a longer secret that is matched on its
// own. It is above minExactLength, because a line of a configuration file is
// more likely to be ordinary text than a whole secret is.
const minLineLength = 16

// lineForms returns the lines of a secret that holds line breaks. A log is
// redacted a line at a time, so the whole value never appears there. The
// markers around a key or a certificate are the same for everybody and are left
// out, or a line that only says that a certificate follows would be lost.
func lineForms(secret string) []string {
	if !strings.ContainsAny(secret, "\r\n") {
		return nil
	}
	var out []string
	for _, line := range strings.FieldsFunc(secret, func(r rune) bool { return r == '\n' || r == '\r' }) {
		line = strings.TrimSpace(line)
		if len(line) < minLineLength || strings.HasPrefix(line, "-----") {
			continue
		}
		out = append(out, line, Plain(line))
		out = append(out, jsonStringForms(line)...)
	}
	return out
}

// loadExact returns the current exact set, which callers must treat as read
// only. It never returns nil, so callers need no guard.
func (r *Redactor) loadExact() *exactSet {
	if p := r.exact.Load(); p != nil {
		return p
	}
	// Reached only by a Redactor built as a zero value rather than through a
	// constructor. Returning an empty set keeps that usable instead of panicking.
	return emptyExactSet
}

var emptyExactSet = &exactSet{filter: newMatcher(nil, false)}

// RegisteredCount reports how many exact forms are registered. It exists for
// tests and for the doctor command; it never reveals the values.
func (r *Redactor) RegisteredCount() int {
	return len(r.loadExact().values)
}

// Registered returns the registered values in every form they are matched in,
// longest first. It exists for one reader: the runner, which has to keep the
// same values out of what it sends to a model and runs in another process. A
// Redactor that was never made has none.
func (r *Redactor) Registered() []string {
	if r == nil {
		return nil
	}
	return append([]string(nil), r.loadExact().values...)
}

// String returns s with every match replaced by the marker.
//
// Redaction is idempotent: applying it to already redacted text changes
// nothing, because the marker matches no rule.
func (r *Redactor) String(s string) string {
	if len(s) > maxLineLength {
		s = s[:maxLineLength] + Truncated
	}

	// Exact values first. A registered value may sit inside a larger structure
	// that a pattern rule would otherwise replace only partly.
	//
	// The filter answers "which registered secrets are in this line" in one
	// pass, so a line with none costs a single scan instead of one scan per
	// registered form. That is the case for almost every line.
	if es := r.loadExact(); !es.filter.empty {
		for _, idx := range es.filter.matchSet(s) {
			s = strings.ReplaceAll(s, es.values[idx], Marker)
		}
	}

	return r.applyRules(s)
}

// Mark is String with another mark. For each secret it asks put what to write in its
// place: the name of the rule that found it, or an empty one for a registered value,
// the whole text, and where the secret stands in it. Writing the secret back leaves
// it as it is, for a caller that knows better than a rule about names. It cuts
// nothing off, whatever the length.
//
// It is for a text that somebody has to go on working with, such as a file that is
// read by a model, where each secret needs a mark of its own.
func (r *Redactor) Mark(s string, put func(rule, text string, from, to int) string) string {
	return r.applyRulesWith(r.MarkKnown(s, put), put)
}

// MarkKnown is Mark for the registered values alone, so the name of the rule is always
// empty.
func (r *Redactor) MarkKnown(s string, put func(rule, text string, from, to int) string) string {
	if es := r.loadExact(); !es.filter.empty {
		for _, idx := range es.filter.matchSet(s) {
			secret := es.values[idx]
			var b strings.Builder
			last := 0
			for {
				i := strings.Index(s[last:], secret)
				if i < 0 {
					break
				}
				from := last + i
				b.WriteString(s[last:from])
				b.WriteString(put("", s, from, from+len(secret)))
				last = from + len(secret)
			}
			b.WriteString(s[last:])
			s = b.String()
		}
	}
	return r.markWords(s, put)
}

// applyRules runs the pattern rules over the whole of s, with no length limit.
// String calls it after its own truncation and exact pass, and Blob calls it
// over text of any size. It never splits s into lines, so a rule whose match
// spans a newline, such as a key name on one line and its value on the next,
// or a PEM block, is matched as it is written.
func (r *Redactor) applyRules(s string) string { return r.applyRulesWith(s, nil) }

// putter writes something in the place of a secret. Nil writes the marker.
type putter = func(rule, text string, from, to int) string

func (r *Redactor) applyRulesWith(s string, put putter) string {
	for _, i := range r.alwaysRun {
		s = applyRule(r.rules[i], s, put)
	}
	if r.ruleFilter == nil || r.ruleFilter.empty {
		return s
	}
	// One pass finds every rule whose prefilter literal is present. A line that
	// looks nothing like a credential runs zero regexps.
	//
	// The pass repeats while the text keeps changing, because a replacement
	// can expose a credential that a previous rule's window straddled. It
	// converges because the marker matches no rule, and maxPasses is a hard
	// stop so that no pattern set, including one a user adds, can turn a log
	// line into an unbounded loop.
	for pass := 0; pass < maxPasses; pass++ {
		hits := r.ruleFilter.matchSet(s)
		if len(hits) == 0 {
			return s
		}
		changed := false
		lastRule := -1
		for _, li := range hits {
			ri := r.ruleOfLit[li]
			if ri == lastRule {
				continue // several literals of the same rule matched
			}
			lastRule = ri
			out := applyRule(r.rules[ri], s, put)
			if out != s {
				s = out
				changed = true
			}
		}
		if !changed {
			return s
		}
	}
	return s
}

// Bytes returns b with every match replaced by the marker. The input is not
// modified.
func (r *Redactor) Bytes(b []byte) []byte {
	return []byte(r.String(string(b)))
}

func applyRule(rule Rule, s string, put putter) string {
	if rule.Group == 0 && put == nil {
		return rule.Pattern.ReplaceAllString(s, Marker)
	}
	if rule.Group == 0 {
		var b strings.Builder
		last := 0
		for _, at := range rule.Pattern.FindAllStringIndex(s, -1) {
			b.WriteString(s[last:at[0]])
			b.WriteString(put(rule.Name, s, at[0], at[1]))
			last = at[1]
		}
		b.WriteString(s[last:])
		return b.String()
	}
	// Every grouped rule goes through the key test, because any of them can
	// cross a newline (a key on one line, its value on the next). Matches on
	// one line take the same path and are replaced exactly as before.
	return applyGroupRejectingKeys(rule, s, put)
}

// isKeyShapedValue reports whether the capture s[vs:ve] of a match that spans a
// newline is a key that begins another pair, so the match must not replace it.
// A credential is replaced; a key is left alone and the scan resumes at it.
//
// The identifier is the capture's text before its first colon or equals sign,
// or the whole capture when it has none. The identifier names a key only when
// it contains a secret keyword.
//
//   - A capture that ends in a separator, with nothing after it on its line,
//     is a key only when its identifier names a secret. Otherwise it is a
//     value: a padded value such as "abc123==" is redacted.
//   - Any other capture is a key when its identifier names a secret and a
//     value follows the separator, on the same line or on a later one. A
//     capture with no separator inside it is a key only when a separator
//     follows it in the text, as in "client_secret:" before its value.
func isKeyShapedValue(s string, vs, ve int) bool {
	capture := s[vs:ve]
	sep := strings.IndexAny(capture, ":=")
	ident := capture
	if sep >= 0 {
		ident = capture[:sep]
	}
	if n := len(capture); n > 0 && (capture[n-1] == ':' || capture[n-1] == '=') && restOfLineBlank(s, ve) {
		return hasSecretKeyword(ident)
	}
	// "tail" is the part of the capture after its separator and "from" is where
	// the rest of the text is read. Nothing is concatenated: the rest of the text
	// can be megabytes long and this runs once per cross-line match.
	var tail string
	from := ve
	if sep >= 0 {
		tail = capture[sep+1:]
	} else {
		j := ve
		for j < len(s) && (s[j] == ' ' || s[j] == '\t') {
			j++
		}
		if j >= len(s) || (s[j] != ':' && s[j] != '=') {
			return false
		}
		from = j + 1
	}
	return hasSecretKeyword(ident) && (strings.TrimLeft(tail, " \t\r\n") != "" || hasNonSpaceAfter(s, from))
}

// hasNonSpaceAfter reports whether s holds a character other than space, tab,
// carriage return or newline at or after i. It stops at the first one.
func hasNonSpaceAfter(s string, i int) bool {
	for ; i < len(s); i++ {
		switch s[i] {
		case ' ', '\t', '\r', '\n':
		default:
			return true
		}
	}
	return false
}

// hasSecretKeyword reports whether ident contains one of the secret keywords,
// ignoring case.
func hasSecretKeyword(ident string) bool {
	lower := strings.ToLower(ident)
	for _, kw := range secretKeywords {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

// restOfLineBlank reports whether s holds only spaces, tabs, or a carriage
// return from index i to the end of its line.
func restOfLineBlank(s string, i int) bool {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r') {
		i++
	}
	return i >= len(s) || s[i] == '\n'
}

// extendOverSeparatedValue returns the end of a credential that follows the
// capture ending at ve, joined to it by a separator, as in "id:secret". The
// capture is the id; the secret after the separator is part of the same
// credential and is replaced with it. It returns ve when no such value follows
// on the same line.
func extendOverSeparatedValue(s string, ve int) int {
	if ve >= len(s) || (s[ve] != ':' && s[ve] != '=') {
		return ve
	}
	j := ve + 1
	for j < len(s) && isCredentialByte(s[j]) {
		j++
	}
	if j == ve+1 {
		return ve
	}
	return j
}

// isCredentialByte reports whether c can appear in a credential captured by the
// secret assignment rule.
func isCredentialByte(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	}
	return strings.IndexByte("/+_.=~-", c) >= 0
}

// applyGroupRejectingKeys replaces the captured group of every match of a
// grouped rule. It finds matches as FindAllStringSubmatchIndex does, with one
// change: a match spanning a newline whose capture is a key that begins another
// pair is skipped, and the scan resumes at the start of that capture, so the
// pair it begins is still matched. A value that is followed by a separator and
// a credential on the same line, as in "id:secret", is replaced whole. Matches
// on one line are replaced exactly as before.
func applyGroupRejectingKeys(rule Rule, s string, put putter) string {
	gi := 2 * rule.Group
	var b strings.Builder
	b.Grow(len(s))
	last := 0
	pos := 0
	for pos <= len(s) {
		loc := rule.Pattern.FindStringSubmatchIndex(s[pos:])
		if loc == nil {
			break
		}
		for k := range loc {
			if loc[k] >= 0 {
				loc[k] += pos
			}
		}
		start, end := loc[0], loc[1]
		if end == start {
			pos = end + 1
		} else {
			pos = end
		}
		if gi+1 >= len(loc) || loc[gi] < 0 {
			continue
		}
		vs, ve := loc[gi], loc[gi+1]
		if strings.Contains(s[start:end], "\n") {
			if isKeyShapedValue(s, vs, ve) {
				pos = vs
				continue
			}
			ve = extendOverSeparatedValue(s, ve)
			if ve > pos {
				pos = ve
			}
		}
		b.WriteString(s[last:vs])
		if put == nil {
			b.WriteString(Marker)
		} else {
			b.WriteString(put(rule.Name, s, vs, ve))
		}
		last = ve
	}
	b.WriteString(s[last:])
	return b.String()
}

// Writer wraps w so that everything written to it is redacted.
//
// It buffers across write boundaries so that a secret split by an unlucky
// flush is still matched: up to carryLimit bytes with no newline are held back
// until either a newline arrives or the carry is full. Close flushes the
// remainder, and callers that produce output must call it.
func (r *Redactor) Writer(w io.Writer) io.WriteCloser {
	return &redactWriter{r: r, w: w}
}

type redactWriter struct {
	r     *Redactor
	w     io.Writer
	mu    sync.Mutex
	carry []byte
}

func (rw *redactWriter) Write(p []byte) (int, error) {
	rw.mu.Lock()
	defer rw.mu.Unlock()
	n := len(p)
	rw.carry = append(rw.carry, p...)
	for {
		i := indexByte(rw.carry, '\n')
		if i < 0 {
			break
		}
		line := rw.carry[:i+1]
		rw.carry = rw.carry[i+1:]
		if _, err := rw.w.Write(rw.r.Bytes(line)); err != nil {
			return n, err
		}
	}
	// A carry that has grown past the limit with no newline is flushed so that
	// an endless line cannot grow memory without bound. The tail that is held
	// back keeps a secret straddling the flush point matchable.
	if len(rw.carry) > carryLimit {
		cut := len(rw.carry) - carryLimit/2
		out := rw.carry[:cut]
		rw.carry = append([]byte(nil), rw.carry[cut:]...)
		if _, err := rw.w.Write(rw.r.Bytes(out)); err != nil {
			return n, err
		}
	}
	return n, nil
}

func (rw *redactWriter) Close() error {
	rw.mu.Lock()
	defer rw.mu.Unlock()
	if len(rw.carry) == 0 {
		return nil
	}
	out := rw.r.Bytes(rw.carry)
	rw.carry = nil
	_, err := rw.w.Write(out)
	return err
}

func indexByte(b []byte, c byte) int {
	for i := range b {
		if b[i] == c {
			return i
		}
	}
	return -1
}

// Stream copies src to dst, redacting line by line.
//
// It is what the artifact scrubber and the subprocess log collector use. A
// line longer than maxLineLength is truncated rather than buffered whole.
func (r *Redactor) Stream(dst io.Writer, src io.Reader) error {
	sc := bufio.NewScanner(src)
	sc.Buffer(make([]byte, 0, 64*1024), maxLineLength)
	for sc.Scan() {
		if _, err := dst.Write(r.Bytes(sc.Bytes())); err != nil {
			return err
		}
		if _, err := dst.Write([]byte{'\n'}); err != nil {
			return err
		}
	}
	return sc.Err()
}
