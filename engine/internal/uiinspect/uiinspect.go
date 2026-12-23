// Package uiinspect holds what an inspection of the interface found, and what
// each finding does to a check.
//
// The runner measures and never judges a merge. This is the other half: the
// shape both sides agree on, the manifest's list of things a project already
// knows about, and the one place a finding is given its policy level.
package uiinspect

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/urlshape"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// RulePrefix begins every rule this inspection raises.
const RulePrefix = "ui."

// RuleUnverified is an inspection that could not look. It is a rule of its own
// because "I looked and it is broken" and "I could not look" are two facts.
const RuleUnverified = "ui.unverified"

// UserRate is how many simulated users met a finding, of those who could have.
type UserRate struct {
	Affected int     `json:"affected"`
	Exposed  int     `json:"exposed"`
	Low      float64 `json:"low"`
	High     float64 `json:"high"`
	First    int     `json:"first"`
}

// Finding is one thing the interface did wrong, or one cost it puts on some.
type Finding struct {
	Kind         string         `json:"kind"`
	Severity     string         `json:"severity"`
	URL          string         `json:"url"`
	Control      string         `json:"control,omitempty"`
	Viewports    []string       `json:"viewports"`
	Condition    string         `json:"condition,omitempty"`
	Confidence   string         `json:"confidence"`
	Detail       string         `json:"detail"`
	Fix          string         `json:"fix"`
	Measured     map[string]any `json:"measured"`
	Users        *UserRate      `json:"users,omitempty"`
	Reproduction []string       `json:"reproduction"`
	// Extra is a finding that only the time left over met. A faster or slower
	// machine might not have, so it is reported and never fails a check.
	Extra bool `json:"extra,omitempty"`
	// SaidHosts are the hosts an error named, as HostHash gives them. They are
	// moved here as the runner's answer is read, and never written anywhere.
	SaidHosts []string `json:"-"`
}

// Report is the `ui` field of the runner's result document.
type Report struct {
	Seed       string    `json:"seed"`
	Persona    string    `json:"persona"`
	Verdict    string    `json:"verdict"`
	Detail     string    `json:"detail"`
	Findings   []Finding `json:"findings"`
	Pages      []string  `json:"pages"`
	Conditions []string  `json:"conditions"`
	Users      int       `json:"users"`
	Map        struct {
		States      int      `json:"states"`
		Transitions int      `json:"transitions"`
		Flows       []string `json:"flows"`
		Unreached   []string `json:"unreached"`
		Refused     []string `json:"refused"`
		// Linked is every place a page that was read links to. Opened and the
		// places in NotOpened add up to it.
		Linked    int         `json:"linked"`
		Opened    int         `json:"opened"`
		NotOpened []NotOpened `json:"notOpened"`
	} `json:"map"`
	Walks struct {
		Taken   int     `json:"taken"`
		Longest int     `json:"longest"`
		Unseen  float64 `json:"unseen"`
		Ended   string  `json:"ended"`
	} `json:"walks"`
	// Unfinished names what the verdict needs and the runner did not get to.
	// Anything in it means the change was not judged, whatever was found.
	Unfinished []string `json:"unfinished"`
	// LeftOut says in one sentence what the time left over did not reach.
	LeftOut    string   `json:"leftOut"`
	Missing    []string `json:"missing"`
	DurationMs int64    `json:"durationMs"`
	// Changed is where the inspection began, filled in by the engine.
	Refused []Refusal `json:"-"`
	// HostKey is what this run's SaidHosts were made with. It is never written.
	HostKey string   `json:"-"`
	Changed []string `json:"changed,omitempty"`
	// Everywhere is set by the engine when the change names no page, and then
	// every place that was looked at is one the change reaches.
	Everywhere bool `json:"everywhere,omitempty"`
	// CoreOnly are the places that decide and had the core checks alone.
	CoreOnly []string `json:"coreOnly,omitempty"`
}

// Decode reads the field, one finding at a time, so a finding this engine
// cannot read is counted out loud and does not take its neighbours with it.
func Decode(raw json.RawMessage) (*Report, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	type plain Report
	doc := struct {
		*plain
		Findings []json.RawMessage `json:"findings"`
	}{plain: &plain{}}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	out := Report(*doc.plain)
	out.Findings = nil
	unread := 0
	for _, r := range doc.Findings {
		var f Finding
		if err := json.Unmarshal(r, &f); err != nil || f.Kind == "" {
			unread++
			continue
		}
		if hashes, ok := f.Measured["saidHosts"].(string); ok {
			f.SaidHosts = strings.Split(hashes, ",")
		}
		delete(f.Measured, "saidHosts")
		out.Findings = append(out.Findings, scrubbed(f))
	}
	// The runner scrubs all of this already. It is done again here because a
	// report leaves the machine, and one side missing an address must not be
	// enough to put it in a pull request comment.
	out.Detail = words(out.Detail)
	out.Missing = wordsOf(out.Missing)
	out.Unfinished = wordsOf(out.Unfinished)
	out.LeftOut = words(out.LeftOut)
	out.CoreOnly = wordsOf(out.CoreOnly)
	out.Pages = wordsOf(out.Pages)
	out.Map.Flows = wordsOf(out.Map.Flows)
	out.Map.Unreached = wordsOf(out.Map.Unreached)
	out.Map.Refused = wordsOf(out.Map.Refused)
	out.Walks.Ended = words(out.Walks.Ended)
	if unread > 0 {
		out.Missing = append(out.Missing, fmt.Sprintf("%d findings from the runner could not be read by this engine.", unread))
	}
	return &out, nil
}

// words is text from a page with its addresses reduced, and without the
// characters that are not text: a page can put a terminal's own commands, or
// letters that turn the line around, in the name of a button.
func words(s string) string {
	return urlshape.ScrubText(strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return ' '
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, s))
}

func wordsOf(list []string) []string {
	out := make([]string, 0, len(list))
	for _, s := range list {
		out = append(out, words(s))
	}
	return out
}

// Redact passes everything a page was able to say through clean. A nil report
// is an inspection that never came back, and has nothing to clean.
func (r *Report) Redact(clean func(string) string) {
	if r == nil {
		return
	}
	all := func(list []string) {
		for i := range list {
			list[i] = clean(list[i])
		}
	}
	r.Detail, r.Walks.Ended, r.LeftOut = clean(r.Detail), clean(r.Walks.Ended), clean(r.LeftOut)
	all(r.Missing)
	all(r.Unfinished)
	all(r.CoreOnly)
	all(r.Pages)
	all(r.Map.Flows)
	all(r.Map.Unreached)
	all(r.Map.Refused)
	// A finding names the host that was refused, and an application chooses it.
	for i := range r.Refused {
		r.Refused[i].Host = clean(r.Refused[i].Host)
	}
	for i := range r.Findings {
		f := &r.Findings[i]
		f.URL, f.Control, f.Condition = clean(f.URL), clean(f.Control), clean(f.Condition)
		f.Detail, f.Fix = clean(f.Detail), clean(f.Fix)
		all(f.Reproduction)
		for k, v := range f.Measured {
			if said, ok := v.(string); ok {
				f.Measured[k] = clean(said)
			}
		}
	}
}

// scrubbed is a finding with every address in its text reduced.
func scrubbed(f Finding) Finding {
	f.URL = urlshape.Reduce(f.URL)
	f.Control = words(f.Control)
	f.Condition = words(f.Condition)
	f.Detail = words(f.Detail)
	f.Fix = words(f.Fix)
	f.Viewports = wordsOf(f.Viewports)
	f.Reproduction = wordsOf(f.Reproduction)
	for k, v := range f.Measured {
		// A measurement is a number or a few words. Anything else is not one
		// this engine knows how to clean, so it is not kept.
		switch v := v.(type) {
		case string:
			f.Measured[k] = words(v)
		case float64, bool:
		default:
			delete(f.Measured, k)
		}
	}
	return f
}

// Ignored splits the findings into those that count and those the manifest
// says are known. A known one is still returned, because a list nobody sees is
// how an accepted problem becomes a forgotten one.
func Ignored(findings []Finding, rules []schema.UIIgnore) (kept, known []Finding) {
	for _, f := range findings {
		hit := false
		for _, r := range rules {
			if r.Kind == f.Kind && (r.Path == "" || strings.TrimRight(r.Path, "/") == strings.TrimRight(f.URL, "/")) {
				hit = true
				break
			}
		}
		if hit {
			known = append(known, f)
		} else {
			kept = append(kept, f)
		}
	}
	return kept, known
}

// reaches reports whether the change can reach where a finding is. A walk that
// began at the change and ended somewhere else reached it by definition. When
// nothing says what changed, every page is taken as reached: a run that found a
// defect and cannot say whose it is must not call it somebody else's.
func reaches(changed []string, f Finding) bool {
	if len(changed) == 0 {
		return true
	}
	if _, walked := f.Measured["walk"]; walked {
		return true
	}
	for _, c := range changed {
		if len(coverage.Match([]coverage.Route{{Kind: coverage.KindPage, Method: "GET", Pattern: c}}, "GET", f.URL)) > 0 {
			return true
		}
	}
	return false
}

// Inspected reports that the interface was looked at to the end of what the
// verdict needs. A defect found on the way does not make a run that stopped
// early into one that judged the change.
func (r *Report) Inspected() bool {
	return r != nil && len(r.Unfinished) == 0 && (r.Verdict == "pass" || r.Verdict == "fail")
}

// Findings gives every finding its level. A nil report is an inspection that
// never came back, which is reported and never read as a clean one. One that
// was stopped before its end is reported the same way, beside whatever it had
// found by then.
func Findings(r *Report, cfg *schema.UI, policy report.Policy) []report.Finding {
	if r != nil && r.Verdict == "skipped" {
		return nil
	}
	var unverified []report.Finding
	if !r.Inspected() {
		title, detail := "The interface was not inspected", "The runner returned no inspection of the interface."
		fix := "Run af test --headed to watch where it stops."
		if r != nil {
			detail = r.Detail
			if len(r.Unfinished) > 0 {
				title = "The interface was not inspected to the end"
				fix += " If the application is only slow where changes are tested, give it longer with ui.duration."
			}
		}
		unverified = keep(report.Finding{
			FromPage: true, Rule: RuleUnverified, Level: policy.Unevaluated,
			Title: title, Detail: detail, Fix: fix, Count: 1,
		})
	}
	if r == nil {
		return unverified
	}
	var rules []schema.UIIgnore
	if cfg != nil {
		rules = cfg.Ignore
	}
	kept, _ := Ignored(r.Findings, rules)
	var out []report.Finding
	for _, f := range kept {
		level := policy.UI
		if level == report.LevelFail && (f.Severity != "defect" || f.Extra || (!r.Everywhere && !reaches(r.Changed, f))) {
			level = report.LevelWarn
		}
		detail := f.Detail
		if host := refusedJustBefore(r.Refused, f); host != "" {
			detail = strings.Replace(detail, ", with nothing made to fail on purpose", "", 1) +
				" This environment had just kept it from reaching " + words(host) + ", as the egress rules say."
			if handled(f) {
				detail += " The answer says somebody else did not answer, which was so."
				if level == report.LevelFail {
					level = report.LevelWarn
				}
			} else {
				detail += " The same will happen on the day " + words(host) + " is down."
			}
		}
		if len(f.Viewports) > 0 {
			detail += " Seen on " + strings.Join(f.Viewports, ", ") + "."
		}
		if f.Users != nil {
			detail += fmt.Sprintf(" %d of %d simulated users met it (%.0f to %.0f percent).",
				f.Users.Affected, f.Users.Exposed, f.Users.Low*100, f.Users.High*100)
		}
		if f.Extra && f.Severity == "defect" {
			detail += " " + foundInExtra
		}
		if len(f.Reproduction) > 0 {
			detail += " To see it: " + strings.Join(f.Reproduction, ", then ") + "."
		}
		out = append(out, keep(report.Finding{
			FromPage: true, Rule: RulePrefix + f.Kind, Level: level, Title: Title(f),
			Detail: detail, Fix: f.Fix, Count: 1, Where: f.URL,
		})...)
	}
	// After them, so that a defect which was seen is what the exit names.
	return append(out, unverified...)
}

// foundInExtra says why a defect does not fail the check that shows it.
const foundInExtra = "It was found in the time left over after the checks that always run, so it does not fail this one."

// Refusal is a call the application made to somebody else and this environment
// did not let out.
type Refusal struct {
	Host string
	At   time.Time
}

// refusedJustBefore names whoever this environment kept the application from
// reaching at the moment a page was answered with an error. The calls overlap,
// so it asks for a refusal in the seconds before the answer and never after.
func refusedJustBefore(refused []Refusal, f Finding) string {
	ms, ok := f.Measured["at"].(float64)
	if f.Kind != "server_error" || !ok {
		return ""
	}
	at := time.UnixMilli(int64(ms))
	for _, r := range refused {
		if since := at.Sub(r.At); since >= 0 && since <= 5*time.Second {
			return r.Host
		}
	}
	return ""
}

// handled reports an answer that says somebody else did not answer, which is
// what an application is meant to say when that is so.
func handled(f Finding) bool {
	status, _ := f.Measured["status"].(float64)
	return status == 502 || status == 503 || status == 504
}

func keep(f report.Finding) []report.Finding {
	if f.Level == report.LevelIgnore {
		return nil
	}
	return []report.Finding{f}
}

// titles are the kinds whose own name does not read as one. Any kind that is
// not here is its name in words, so a new one from the runner needs nothing.
var titles = map[string]string{
	"almost_a_token":      "Colour almost from the palette",
	"animates_layout":     "Animation that stutters",
	"back_ignored":        "Back button ignored",
	"code_disclosed":      "Sign in code given away",
	"code_not_checked":    "Any sign in code accepted",
	"copies_wrong":        "Copies the wrong thing",
	"does_not_add_up":     "Total does not add up",
	"enter_does_another":  "Enter presses the wrong button",
	"gone_on_phone":       "Cannot be reached on a phone",
	"hidden_under_header": "Heading hidden under the header",
	"limit_only_on_page":  "Limit on guesses only on the screen",
	"lost_on_reload":      "Address shows something else when opened again",
	"picks_another":       "Keyboard picks the wrong option",
	"rejects_real_people": "Real names or addresses refused",
	"still_signed_in":     "Signing out does not sign out",
	"under_browser_bar":   "Button under the phone browser's bar",
	"wrong_order":         "Sorted in the wrong order",
}

// Title is the finding in a few words, with the place it happened.
func Title(f Finding) string {
	name, ok := titles[f.Kind]
	if !ok {
		name = strings.ReplaceAll(f.Kind, "_", " ")
		name = strings.ToUpper(name[:1]) + name[1:]
	}
	if f.Condition != "" {
		name += " under " + strings.ReplaceAll(f.Condition, "_", " ")
	}
	return name + " on " + f.URL
}

// Unfinished is what the verdict needs and the inspection has no answer for, as
// one line however much of it there is. The runner names it in a field of its
// own. What only the time left over did not reach is in LeftOut, and a limit a
// finished inspection has as well, such as a control it leaves alone because
// pressing it would delete something, is in Missing.
func Unfinished(r *Report) []string {
	if r == nil || len(r.Unfinished) == 0 {
		return nil
	}
	return []string{"The inspection of the interface did not get to: " + strings.Join(first(r.Unfinished, 5), ", ")}
}

// Summary is the inspection in one line, for a report that has room for one.
// It names what was not reached beside what was, so the line cannot be read as
// more than it is.
func Summary(r *Report, cfg *schema.UI) string {
	if r.Verdict == "skipped" || r.Verdict == "blocked" {
		return "Interface: " + r.Detail
	}
	s := fmt.Sprintf("Interface: %d screens, %d flows and %d longer walks, up to %d steps from ",
		r.Map.States, len(r.Map.Flows), r.Walks.Taken, r.Walks.Longest)
	switch {
	case len(r.Changed) == 0:
		s += "the start page."
	case len(r.Changed) > 3:
		s += fmt.Sprintf("%s and %d more changed pages.", strings.Join(r.Changed[:3], ", "), len(r.Changed)-3)
	default:
		s += strings.Join(r.Changed, ", ") + "."
	}
	s += linked(r)
	if r.Walks.Ended == "budget" {
		s += fmt.Sprintf(" There is always another flow: about %.0f in 100 more would show something new.", r.Walks.Unseen*100)
	}
	if n := len(r.Map.Unreached); n > 0 {
		s += fmt.Sprintf(" Never reached: %s.", strings.Join(first(r.Map.Unreached, 5), ", "))
	}
	if cfg != nil {
		if _, known := Ignored(r.Findings, cfg.Ignore); len(known) > 0 {
			s += fmt.Sprintf(" %d accepted by the manifest.", len(known))
		}
	}
	return s
}

// NotOpened is how many linked places were not opened for one reason.
type NotOpened struct {
	Why    string `json:"why"`
	Places int    `json:"places"`
}

// linked says how many places are linked and what became of them. Where the
// numbers do not add up a page was left out and nobody knows why, and the line
// says that too.
func linked(r *Report) string {
	if r.Map.Linked == 0 {
		return ""
	}
	not, why := 0, make([]string, 0, len(r.Map.NotOpened))
	for _, n := range r.Map.NotOpened {
		not += n.Places
		why = append(why, fmt.Sprintf("%d because %s", n.Places, words(n.Why)))
	}
	s := fmt.Sprintf(" Linked places: %d, opened %d, not opened %d", r.Map.Linked, r.Map.Opened, not)
	if len(why) > 0 {
		s += " (" + strings.Join(why, ", ") + ")"
	}
	if lost := r.Map.Linked - r.Map.Opened - not; lost != 0 {
		s += fmt.Sprintf(". These numbers do not add up: %d are unexplained", lost)
	}
	return s + "."
}

func first(list []string, n int) []string {
	if len(list) <= n {
		return list
	}
	return append(append([]string{}, list[:n]...), fmt.Sprintf("and %d more", len(list)-n))
}

// NotLookedAt are the sentences that say what an inspection which finished still
// did not do, each short enough to be read whole in a comment.
func NotLookedAt(r *Report) []string {
	if r == nil {
		return nil
	}
	var out []string
	if len(r.CoreOnly) > 0 {
		out = append(out, "Core checks only, for being furthest from the change: "+strings.Join(first(r.CoreOnly, 3), ", "))
	}
	if r.LeftOut != "" {
		out = append(out, r.LeftOut)
	}
	return out
}

// HostHash is what the runner makes of a host name it finds in an error, so that
// a host this environment refused can be asked for in Finding.SaidHosts.
func HostHash(key, host string) string {
	mac := hmac.New(sha256.New, []byte(key))
	_, _ = mac.Write([]byte(strings.ToLower(host)))
	return hex.EncodeToString(mac.Sum(nil))
}
