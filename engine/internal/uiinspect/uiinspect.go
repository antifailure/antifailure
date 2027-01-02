// Package uiinspect holds what an inspection of the interface found, and what
// each finding does to a check.
//
// The runner measures and never judges a merge. This is the other half: the
// shape both sides agree on, the manifest's list of things a project already
// knows about, and the one place a finding is given its policy level.
package uiinspect

import (
	"encoding/json"
	"fmt"
	"slices"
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
	// Ask is this finding as a question to the target branch, in the runner's own
	// words. It holds raw addresses, so it is in no report and in no log.
	Ask json.RawMessage `json:"-"`
	// Same is equal for the findings of two pages that are one error, and empty when nobody
	// can say so. See once.
	Same string `json:"-"`
	// Before is what the target branch answered, and nil when it was not asked.
	Before *Answer `json:"-"`
}

// Report is the `ui` field of the runner's result document.
type Report struct {
	VisitorOnly bool `json:"visitor_only,omitempty"`
	// Service is the web service that was inspected, and empty for the first one.
	Service string `json:"service,omitempty"`
	// NotOpened names each web service the inspection did not open, and why.
	NotOpened []string `json:"not_opened,omitempty"`
	// Also are the inspections of the project's other web services. See Join.
	Also []*Report `json:"also,omitempty"`

	Seed     string    `json:"seed"`
	Persona  string    `json:"persona"`
	Verdict  string    `json:"verdict"`
	Detail   string    `json:"detail"`
	Findings []Finding `json:"findings"`
	Pages    []string  `json:"pages"`
	// Inspected is the pages whose own checks all finished with nothing left
	// out. An older runner sends none, and then nothing is called fixed.
	Inspected []string `json:"inspected"`
	// Looked is the pages that were checked, also where a small limit left a gap. The
	// inspection has a limit of pages, and Pages names those past it too.
	Looked     []string `json:"looked,omitempty"`
	Conditions []string `json:"conditions"`
	Users      int      `json:"users"`
	Map        struct {
		States      int      `json:"states"`
		Transitions int      `json:"transitions"`
		Flows       []string `json:"flows"`
		Unreached   []string `json:"unreached"`
		Refused     []string `json:"refused"`
	} `json:"map"`
	Walks struct {
		Taken   int     `json:"taken"`
		Longest int     `json:"longest"`
		Unseen  float64 `json:"unseen"`
		Ended   string  `json:"ended"`
	} `json:"walks"`
	Missing    []string `json:"missing"`
	DurationMs int64    `json:"durationMs"`
	// HomeMissing is what "/" answers when it is missing and nothing in the
	// project says that a page belongs there. 0 when it is not so.
	HomeMissing int `json:"homeMissing,omitempty"`
	// NoChange is set by the engine when it is proven that nothing differs from
	// the base. Unread is why the change could not be read, which excuses nothing.
	NoChange bool   `json:"noChange,omitempty"`
	Unread   string `json:"unread,omitempty"`
	// Loose is the first file that is not committed, when only such files differ.
	Loose string `json:"loose,omitempty"`
	// Changed is where the inspection began, filled in by the engine.
	Refused []Refusal `json:"-"`
	// RefusedUnread says the log of refused calls could not be read, so an empty
	// Refused does not mean that nothing was refused.
	RefusedUnread bool `json:"-"`
	// Unruled are the hosts a page asked for that the egress rules refused without a
	// rule that names them. A host somebody blocked by name is not here: the page is
	// meant to work without it, and is judged as it is.
	Unruled []string `json:"-"`
	Changed []string `json:"changed,omitempty"`
	// Stopped is why the inspection ended before its end.
	Stopped string `json:"stopped,omitempty"`
	// NotCompared is why no finding could be looked for on the target branch.
	NotCompared string `json:"notCompared,omitempty"`
	// RefusedBefore are the hosts the target branch asked for while it was asked
	// about findings, and that no rule mentions.
	RefusedBefore []string `json:"-"`
	// Taken are wrong answers that the change took. They are no findings until the version
	// before it is known to have refused them, so they are in no report. See WasRefused.
	Taken []Finding `json:"-"`
	// Leftover is what the environment of the target branch did not remove.
	Leftover []Leftover `json:"-"`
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
	out.Findings, out.Also, out.NotOpened, out.Service = nil, nil, nil, ""
	unread := 0
	for _, r := range doc.Findings {
		f, ok := decoded(r)
		if !ok {
			unread++
			continue
		}
		out.Findings = append(out.Findings, f)
	}
	out.Taken = takenOf(raw)
	// The runner scrubs all of this already. It is done again here because a
	// report leaves the machine, and one side missing an address must not be
	// enough to put it in a pull request comment.
	out.Detail, out.Stopped = words(out.Detail), words(out.Stopped)
	out.Missing = wordsOf(out.Missing)
	out.Pages = wordsOf(out.Pages)
	for i, page := range out.Inspected {
		// As scrubbed does to the address of a finding, so the two still match.
		out.Inspected[i] = urlshape.Reduce(page)
	}
	for i, page := range out.Looked {
		out.Looked[i] = urlshape.Reduce(page)
	}
	out.Map.Flows = wordsOf(out.Map.Flows)
	out.Map.Unreached = wordsOf(out.Map.Unreached)
	out.Map.Refused = wordsOf(out.Map.Refused)
	out.Walks.Ended = words(out.Walks.Ended)
	if unread > 0 {
		out.Missing = append(out.Missing, fmt.Sprintf("%d findings from the runner could not be read by this engine.", unread))
	}
	return &out, nil
}

// words is text from a page with its addresses reduced, and only its letters.
func words(s string) string { return urlshape.ScrubText(letters(s)) }

// letters is text without the characters that are not text: a page can put a
// terminal's own commands, or letters that turn the line around, in the name of
// a button, and a change can do so in the name of a file.
func letters(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return ' '
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, s)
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
	for _, other := range r.Also {
		other.Redact(clean)
	}
	all(r.NotOpened)
	r.NotCompared, r.Stopped = clean(r.NotCompared), clean(r.Stopped)
	r.Detail, r.Walks.Ended, r.Loose = clean(r.Detail), clean(r.Walks.Ended), clean(r.Loose)
	all(r.Missing)
	all(r.Pages)
	all(r.Inspected)
	all(r.Looked)
	all(r.Map.Flows)
	all(r.Map.Unreached)
	all(r.Map.Refused)
	// A finding names the host that was refused, and an application chooses it.
	for i := range r.Refused {
		r.Refused[i].Host = clean(r.Refused[i].Host)
	}
	for _, f := range r.everyFinding() {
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

// everyFinding is every finding a page could put words in, also those that are none yet.
func (r *Report) everyFinding() []*Finding {
	var out []*Finding
	for i := range r.Findings {
		out = append(out, &r.Findings[i])
	}
	for i := range r.Taken {
		out = append(out, &r.Taken[i])
	}
	return out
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
// no page can be tied to the change, all are taken as reached: a run that found a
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

// Findings gives every finding its level. A nil report is an inspection that
// never came back, which is reported and never read as a clean one.
//
// An inspection that stopped keeps what it had found by then.
func Findings(r *Report, cfg *schema.UI, policy report.Policy) []report.Finding {
	var out []report.Finding
	if r == nil || r.Verdict == "blocked" {
		title, detail := "The interface was not inspected", "The runner returned no inspection of the interface."
		if r != nil {
			detail = r.Detail
			if len(r.Findings) > 0 {
				title = "The inspection of the interface did not finish"
			}
		}
		out = keep(report.Finding{
			FromPage: true, Rule: RuleUnverified, Level: policy.Unevaluated,
			Title: title, Detail: detail,
			Fix: "Run af test --headed to watch where it stops.", Count: 1,
		})
		if r == nil {
			return out
		}
	}
	kept, _ := Ignored(r.Findings, ignoreRules(cfg))
	found, _ := told(r, kept, policy)
	return append(out, found...)
}

// told is what the report says of these findings, and for each of them its place in that,
// or -1 for one that is not said. One error on several pages is said once.
func told(r *Report, kept []Finding, policy report.Policy) (out []report.Finding, at []int) {
	also, repeats := alike(r, kept)
	each := make([]report.Finding, len(kept))
	for i, f := range kept {
		level, detail, notChecked := judge(r, f, policy)
		detail += also[i]
		if level == report.LevelFail {
			var said string
			level, said, notChecked = weighed(r, f)
			detail += said
		}
		if len(f.Viewports) > 0 {
			detail += " Seen on " + strings.Join(f.Viewports, ", ") + "."
		}
		if f.Users != nil {
			detail += fmt.Sprintf(" %d of %d simulated users met it (%.0f to %.0f percent).",
				f.Users.Affected, f.Users.Exposed, f.Users.Low*100, f.Users.High*100)
		}
		if len(f.Reproduction) > 0 {
			detail += " To see it: " + strings.Join(f.Reproduction, ", then ") + "."
		}
		each[i] = report.Finding{
			FromPage: true, Rule: RulePrefix + f.Kind, Level: level, Title: Title(f),
			Detail: detail, Fix: f.Fix, Count: 1, Where: f.URL, NotChecked: notChecked,
			Older: !notChecked && f.Before != nil && f.Before.Before == BeforeSeen,
		}
	}
	first := once(r, kept, each)
	at = make([]int, len(kept))
	for i := range kept {
		at[i] = -1
		if first[i] == i && !repeats[i] && each[i].Level != report.LevelIgnore {
			at[i] = len(out)
			out = append(out, each[i])
		}
	}
	for i := range kept {
		if first[i] != i {
			at[i] = at[first[i]]
		}
	}
	return out, at
}

// HomeUnknown says that "/" is missing. why is how this change could have taken a
// page away from there, and then it is a warning, put first. An API with nothing
// at "/" is healthy, so it never fails a check, and without a reason it is only
// named among the limits of the inspection.
//
// why quotes the name of a file, which whoever wrote the change chose, so it is
// cleaned here, where the finding is made. Its slashes are a path and no address,
// so nothing in it is reduced. The comment writes it as text.
func (r *Report) HomeUnknown(why string) {
	if r.HomeMissing == 0 {
		return
	}
	if why == "" {
		r.Missing = append(r.Missing, fmt.Sprintf(`"/" answers %d, and no page was looked for there.`, r.HomeMissing))
		return
	}
	why = letters(coverage.Sanitize(why))
	r.Findings = append([]Finding{{
		Kind: "home_missing", Severity: "advice", URL: "/", Confidence: "medium",
		Detail: fmt.Sprintf(`"/" answers %d, and %s. Nobody could tell whether there was a page before.`, r.HomeMissing, why),
		Fix:    `Look whether "/" showed a page before this change, and put it back if it did.`,
	}}, r.Findings...)
}

// judge is the level a finding has by itself and the words that go with it, before
// the target branch is asked.
func judge(r *Report, f Finding, policy report.Policy) (level report.Level, detail string, notChecked bool) {
	level = policy.UI
	if level == report.LevelFail && (f.Severity != "defect" || r.NoChange || !reaches(r.Changed, f) && !provenNew(f)) {
		level = report.LevelWarn
	}
	detail = f.Detail
	if host := refusedJustBefore(r.Refused, f); host != "" {
		detail = strings.Replace(detail, ", with nothing made to fail on purpose", "", 1) +
			" This app copy had just kept it from reaching " + words(host) + ", as the rules for outside calls say."
		if handled(f) {
			detail += " The answer says somebody else did not answer, which was so."
			if level == report.LevelFail {
				level = report.LevelWarn
			}
		} else {
			detail += " The same will happen on the day " + words(host) + " is down."
		}
	}
	if r.NoChange {
		detail += " No file that git tracks differs from the base, so this change did not cause it."
	}
	why := withheld(r, f)
	if why != "" {
		detail += why
		if level == report.LevelFail {
			level = report.LevelWarn
		}
	}
	return level, detail, why != ""
}

// provenNew is a wrong answer that the version before the change refused and the change
// takes. Both were asked the same, so the change did it, on whichever page it is.
func provenNew(f Finding) bool {
	return f.Kind == NoLongerRefused && f.Before != nil && f.Before.Before == BeforeNotSeen
}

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
	NoLongerRefused:       "Wrong answer no longer refused",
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

// cutShort open the sentences the runner writes when a check it had planned got
// no answer. The rest of Missing is limits a finished inspection has as well,
// such as a control it leaves alone because pressing it would delete something.
var cutShort = []string{"Did not finish ", "The time ran out before "}

const inspectionStopped = "The inspection stopped: "

// Unfinished is what the inspection planned and has no answer for. Summary
// counts what was seen, so without this an inspection that ended early reads as
// one that finished.
func Unfinished(r *Report) []string {
	if r == nil {
		return nil
	}
	var out []string
	if strings.HasPrefix(r.Detail, inspectionStopped) {
		said := "The inspection of the interface stopped before the end"
		if why := strings.TrimRight(strings.TrimSpace(r.Stopped), "."); why != "" {
			said += ": " + why
		}
		out = append(out, said)
	}
	for _, m := range r.Missing {
		if slices.ContainsFunc(cutShort, func(p string) bool { return strings.HasPrefix(m, p) }) {
			out = append(out, m)
		}
	}
	for i := range out {
		out[i] = r.said(out[i])
	}
	for _, other := range r.Also {
		out = append(out, Unfinished(other)...)
	}
	return out
}

// Summary is the inspection in one line, for a report that has room for one.
// It names what was not reached beside what was, so the line cannot be read as
// more than it is.
func Summary(r *Report, cfg *schema.UI) string {
	return strings.Join(Summaries(r, cfg), " ")
}

// Summaries is that line for each web service. A run keeps them apart, so that one
// which finished says nothing for another which did not.
func Summaries(r *Report, cfg *schema.UI) []string {
	out := []string{summaryOf(r, cfg)}
	for _, other := range r.Also {
		out = append(out, Summaries(other, cfg)...)
	}
	return out
}

func summaryOf(r *Report, cfg *schema.UI) string {
	name := "Interface"
	if r.Service != "" {
		name = "Interface of " + r.Service
	}
	if r.Verdict == "skipped" || r.Verdict == "blocked" {
		return name + ": " + r.Detail
	}
	s := fmt.Sprintf("%s: %d screens, %d flows and %d longer walks, up to %d steps from ",
		name, r.Map.States, len(r.Map.Flows), r.Walks.Taken, r.Walks.Longest)
	switch {
	case len(r.Changed) == 0:
		s += "the start page." + untied(r)
	case len(r.Changed) > 3:
		s += fmt.Sprintf("%s and %d more changed pages.", strings.Join(r.Changed[:3], ", "), len(r.Changed)-3)
	default:
		s += strings.Join(r.Changed, ", ") + "."
	}
	if r.Walks.Ended == "budget" {
		s += fmt.Sprintf(" There is always another flow: about %.0f in 100 more would show something new.", r.Walks.Unseen*100)
	}
	if n := len(r.Map.Unreached); n > 0 {
		s += fmt.Sprintf(" Never reached: %s.", strings.Join(first(r.Map.Unreached, 5), ", "))
	}
	if cfg != nil {
		if _, known := Ignored(r.Findings, cfg.Ignore); len(known) > 0 {
			s += fmt.Sprintf(" %d accepted by antifailure.yaml.", len(known))
		}
	}
	return s
}

// untied says why no page is named as changed. Three different things look alike
// there, and only the first lets a defect off.
func untied(r *Report) string {
	switch {
	case r.NoChange:
		return " No file that git tracks differs from the base, and there is no new one, so no page is reached by this change."
	case r.Unread != "":
		return " The change could not be read, because " + r.Unread + ". What was found may be older than it."
	case r.Loose != "":
		return " Only files that are not committed differ from the base, the first of them " + r.Loose + ", so what was found may be older."
	}
	return " No page could be tied to this change, so what was found may be older than it."
}

func first(list []string, n int) []string {
	if len(list) <= n {
		return list
	}
	return append(append([]string{}, list[:n]...), fmt.Sprintf("and %d more", len(list)-n))
}
