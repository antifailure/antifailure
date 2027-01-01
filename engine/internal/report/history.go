package report

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/coverage"
)

// What a run tells the control plane about each of its checks, so that the next
// run can be compared with it.
//
// Nothing here says new or fixed. The control plane does, for this report and
// for the console, in web/apps/api/src/checkhistory.ts. This side has two jobs:
// give every check a name that stays the same between runs, and say what the
// run looked at, because the absence of a finding means something only then.

// MaxHistoryChecks is the most checks one run may send. The control plane has
// the same number.
const MaxHistoryChecks = 500

// HistoryCheck is one check and what this run says about it.
type HistoryCheck struct {
	// Key stays the same between runs: the kind, the rule and the place.
	Key    string `json:"key"`
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Place  string `json:"place,omitempty"`
	Title  string `json:"title,omitempty"`
	Result string `json:"result"`
	Reason string `json:"reason,omitempty"`
	// NewScope is what a run must have looked at before the absence of this
	// finding means that it did not have it, and GoneScope before it means that
	// the finding is gone. Empty means that no run can show it.
	NewScope  string `json:"new_scope,omitempty"`
	GoneScope string `json:"gone_scope,omitempty"`
	// Of is the finding this came from, so that the answer finds its way back.
	Of *Finding `json:"-"`
}

// History is everything one run says about its checks.
type History struct {
	Checks    []HistoryCheck
	Looked    []string
	Truncated bool
	// Complete is false for a run that was refused, never had an environment or
	// was stopped. Its silence about a finding says nothing.
	Complete bool
	Reason   string
}

// Comparison is the control plane's answer about one run.
type Comparison struct {
	// Base is what it was compared with. Nil means there was nothing.
	Base *ComparisonBase `json:"base"`
	// Branch is the branch that was asked about, whether or not it has a run.
	Branch    string            `json:"branch"`
	Relations map[string]string `json:"relations"`
	Fixed     []NamedCheck      `json:"fixed"`
	// Quiet is what did not fail this time and comes and goes on the base
	// branch, so one good run does not show that it is fixed.
	Quiet []NamedCheck `json:"quiet,omitempty"`
	// Decided names the run that had the last answer about a check, for those
	// where that was not the run in Base.
	Decided map[string]ComparisonRun `json:"decided,omitempty"`
}

// NamedCheck is a check of the base branch that this run did not have.
type NamedCheck struct {
	Key   string `json:"key"`
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	Place string `json:"place,omitempty"`
	Title string `json:"title,omitempty"`
}

// ComparisonRun is one run of the base branch, or one pull request merged into it.
type ComparisonRun struct {
	Commit      string `json:"commit"`
	PullRequest int    `json:"pull_request"`
}

// ComparisonBase is the run a comparison was made with.
type ComparisonBase struct {
	Branch string `json:"branch"`
	// Source is "merged" when the branch has no run of its own, and the last
	// pull request merged into it was used.
	Source      string `json:"source"`
	Commit      string `json:"commit"`
	PullRequest int    `json:"pull_request"`
}

// The kinds of check a history holds.
const (
	historyWorkflow  = "workflow"
	historyInvariant = "invariant"
	historyCheck     = "check"
	historyFinding   = "finding"
	historyNone      = "none"
)

// counted are the findings that only add up what has a line of its own.
var counted = []string{"workflows_unverified", "unevaluated", ruleCheckFailed}

// lineNumber is where in a file, which moves whenever a line above it does.
var lineNumber = regexp.MustCompile(`(:\d+)+$`)

// counter is which of many responses a value was seen in, which is the order
// they happened to arrive in: "a rendered page (#26)".
var counter = regexp.MustCompile(`\s*\(#\d+\)`)

var digits = regexp.MustCompile(`\d+`)

// SteadyWords takes the numbers out of a name a page chose, such as the "3" in
// "Cart (3)", so that the same button is the same button tomorrow.
func SteadyWords(s string) string {
	return digits.ReplaceAllString(strings.Join(strings.Fields(s), " "), "#")
}

// HistoryKey names one check for as long as it is the same check.
func HistoryKey(kind string, parts ...string) string {
	return kind + "|" + strings.Join(parts, "|")
}

// HistoryOptions is what a run does not know about itself.
type HistoryOptions struct {
	// Interface and InterfaceLooked come from uiinspect.History, which knows
	// which button a finding was on and which pages were read, so the findings
	// of the interface are not made again here.
	Interface       []HistoryCheck
	InterfaceLooked []string
	// Policy says which rules are on. A rule that is off looked at nothing.
	Policy Policy
	// P95Increase and ErrorRate are the limits load is held to.
	P95Increase, ErrorRate float64
}

// History is what this run says about each of its checks. Call it on a redacted
// run: it cuts long texts, and half a secret is one that nothing recognises.
func (r Run) History(opts HistoryOptions) History {
	h := History{Complete: true}
	switch {
	case r.Skipped != "":
		h.Complete, h.Reason = false, "the run was refused before it started"
	case r.Stopped != "":
		h.Complete, h.Reason = false, "the app copy did not start"
	}

	at := map[string]int{}
	add := func(c HistoryCheck) {
		// Two findings can have one name, such as two statements on one table.
		// Both stay, so both get the answer, with the worse result on each.
		if i, seen := at[c.Key]; seen {
			if c.Of == nil {
				return
			}
			if c.Result == VerdictFail {
				h.Checks[i].Result = VerdictFail
			}
		} else {
			at[c.Key] = len(h.Checks)
		}
		h.Checks = append(h.Checks, c)
	}
	for _, w := range r.Workflows {
		c := HistoryCheck{Key: HistoryKey(historyWorkflow, w.Name), Kind: historyWorkflow, Name: w.Name, Result: historyNone}
		switch v := read(w.Verdict); v {
		case VerdictPass, VerdictFail, VerdictFlaky:
			c.Result = v
		default:
			c.Reason = clipped(w.Detail)
		}
		add(c)
	}
	for _, i := range r.Invariants {
		// A database message can quote a row, and this leaves the machine.
		i = i.ForSharing()
		c := HistoryCheck{Key: HistoryKey(historyInvariant, i.Name), Kind: historyInvariant, Name: i.Name, Result: VerdictPass}
		switch {
		case i.Error != "":
			c.Result, c.Reason = historyNone, clipped(i.Error)
		case !i.Held:
			c.Result = VerdictFail
		}
		add(c)
	}
	for _, k := range r.Checks {
		c := HistoryCheck{Key: HistoryKey(historyCheck, k.Name), Kind: historyCheck, Name: k.Name, Result: historyNone}
		if v := read(k.Verdict); v == VerdictPass || v == VerdictFail {
			c.Result = v
		} else {
			c.Reason = clipped(k.Detail)
		}
		add(c)
	}

	for _, c := range opts.Interface {
		add(c)
	}
	for i := range r.Findings {
		f := &r.Findings[i]
		// A finding that says nobody looked is a gap and not a problem, and one
		// from a page has come in above.
		if couldNotLook(*f) || slices.Contains(counted, f.Rule) || strings.HasPrefix(f.Rule, "ui.") {
			continue
		}
		result := historyResult(f.Level)
		if result == "" {
			continue
		}
		for _, place := range r.places(*f) {
			newScope, goneScope := r.scopes(f.Rule, place, opts)
			key := HistoryKey(historyFinding, f.Rule, place)
			if f.NewHere {
				// Not the old one with the same rule and place. The branch keeps it one
				// row over the runs of a pull request, and apart from the next one's.
				key = HistoryKey(historyFinding, f.Rule, place, "new here", r.Branch)
			}
			add(HistoryCheck{
				Key: key, Kind: historyFinding, Name: f.Rule,
				Place: place, Title: clipped(titleAt(*f, place)), Result: result,
				NewScope: newScope, GoneScope: goneScope, Of: f,
			})
		}
	}
	h.Looked = append(r.looked(opts), opts.InterfaceLooked...)
	if v := r.Verification; v != nil && slices.Contains(h.Looked, lookedMasking) {
		// The scan ran, and these columns it could not read. Nothing about them
		// is known, which their absence would not say.
		for _, column := range v.Unread {
			add(HistoryCheck{
				Key: HistoryKey(historyFinding, "masking", column), Kind: historyFinding, Name: "masking",
				Place: column, Title: titleAt(Finding{Rule: "masking"}, column),
				Result: historyNone, Reason: "the column could not be read",
				NewScope: lookedMasking, GoneScope: lookedMasking,
			})
		}
	}
	if len(h.Checks) > MaxHistoryChecks {
		h.Checks, h.Truncated = h.Checks[:MaxHistoryChecks], true
	}
	return h
}

func historyResult(level Level) string {
	switch level {
	case LevelFail:
		return VerdictFail
	case LevelWarn:
		return "warn"
	}
	return ""
}

// HistoryResult is a finding's level in the words of a history, and empty for
// one the policy ignores.
func HistoryResult(level Level) string { return historyResult(level) }

// The parts of a run that can be shown to have looked.
const (
	lookedMasking   = "masking"
	lookedCleanup   = "cleanup"
	lookedLoad      = "load"
	lookedCoverage  = "coverage"
	lookedEgress    = "egress"
	lookedMigration = "migration:"
	lookedChaos     = "chaos:"
	// lookedInvariants ends the scope of a fault around which the project's own
	// invariants were asked.
	lookedInvariants = ":invariants"
)

// maxUnread is how many unread columns get a line of their own. With more, the
// run does not say that it read the copy at all.
const maxUnread = 100

// loadErrorRate is what load.Result calls its limit on failed requests. Every
// other limit has the name of a route.
const loadErrorRate = "error rate"

// teardownFailed is the place of a teardown that ended in an error, which knows
// only a part of what it left.
const teardownFailed = "teardown"

// places are where a finding is. Two hosts nobody declared are two problems,
// and fixing one of them must not read as a third.
func (r Run) places(f Finding) []string {
	switch f.Rule {
	case "masking":
		if v := r.Verification; v != nil && len(v.Open) > 0 {
			return distinct(v.Open)
		}
	case "cleanup":
		if c := r.Cleanup; c != nil && c.Error != "" {
			return distinct(append([]string{teardownFailed}, c.Kinds...))
		} else if c != nil && len(c.Kinds) > 0 {
			return distinct(c.Kinds)
		}
	case "egress_surprise", "egress_unsubstituted_credential":
		return strings.Split(f.Where, ", ")
	case "migration_rewrite":
		return coverage.SplitNames(f.Where)
	case "load_regression":
		if l := r.Load; l != nil && len(l.Regressed) > 0 {
			return distinct(l.Regressed)
		}
	}
	return []string{lineNumber.ReplaceAllString(counter.ReplaceAllString(f.Where, ""), "")}
}

// distinct leaves out what is there twice: two detectors can open one column.
func distinct(in []string) []string {
	out := slices.Clone(in)
	slices.Sort(out)
	return slices.Compact(out)
}

// titleAt is what a finding says about one of its places. The finding's own
// title counts all of them.
func titleAt(f Finding, place string) string {
	switch {
	case place == "":
	case f.Rule == "masking":
		return place + " still holds what looks like real data."
	case f.Rule == "cleanup" && place == teardownFailed:
		return "Cleanup failed."
	case f.Rule == "cleanup":
		return "Cleanup left something behind: " + place + "."
	case f.Rule == "load_regression" && place == loadErrorRate:
		return "Too many requests failed under load."
	case f.Rule == "load_regression":
		return place + " is slower under load than the limit allows."
	case f.Rule == "egress_surprise" && f.Setup:
		return "A page asked the test browser for " + place + ", which antifailure.yaml does not mention."
	case f.Rule == "egress_surprise":
		return "The app copy tried to reach " + place + ", which antifailure.yaml does not mention."
	case f.Rule == "egress_unsubstituted_credential":
		return "A request to " + place + " left under a sandbox rule without the credential being replaced."
	}
	return f.Title
}

// scopes says what has to have been looked at before the absence of a finding
// means anything. A rule that is not here is compared only with a run that has
// the same finding: whether its check looked at that place is not recorded, and
// a guess would call something fixed that nobody looked at.
//
// The name of a limit is in the scope, so a run with a looser limit did not look
// for what a stricter one found, and does not read as the repair of it.
func (r Run) scopes(rule, place string, opts HistoryOptions) (newScope, goneScope string) {
	switch {
	case rule == "masking":
		return lookedMasking, lookedMasking
	case rule == "cleanup":
		return lookedCleanup, lookedCleanup
	case rule == "load_regression":
		return loadScope(place, opts), loadScope(place, opts)
	case rule == RuleRouteCoverage:
		return coverageScope(opts), coverageScope(opts)
	case strings.HasPrefix(rule, "egress_"):
		// A host that was not called may be one nothing made it call this time.
		return lookedEgress, ""
	case strings.HasPrefix(rule, "migration_"):
		// A migration that is no longer pending was not looked at again.
		return lookedMigration + rule, ""
	case strings.HasPrefix(rule, "chaos.") && place != "":
		fault := lookedChaos + strings.TrimPrefix(place, "fault ")
		if strings.HasPrefix(rule, "chaos.invariant.") {
			fault += lookedInvariants
		}
		return fault, fault
	}
	return "", ""
}

func loadScope(place string, opts HistoryOptions) string {
	if place == loadErrorRate {
		return fmt.Sprintf("%s:errors%g", lookedLoad, opts.ErrorRate)
	}
	return fmt.Sprintf("%s:p95+%g:%s", lookedLoad, opts.P95Increase, place)
}

func coverageScope(opts HistoryOptions) string {
	return fmt.Sprintf("%s:%g", lookedCoverage, opts.Policy.CoverageMinRatio)
}

// looked is the parts of the run that looked, with a rule that was on.
func (r Run) looked(opts HistoryOptions) []string {
	on := func(l Level) bool { return l == LevelFail || l == LevelWarn }
	p := opts.Policy
	var out []string
	if v := r.Verification; v != nil && v.Columns > 0 && v.RowsSampled > 0 && v.Unavailable == "" && on(p.Masking) && len(v.Unread) <= maxUnread {
		out = append(out, lookedMasking)
	}
	if r.Cleanup != nil && r.Cleanup.Error == "" && on(p.Cleanup) {
		out = append(out, lookedCleanup)
	}
	if l := r.Load; l != nil && l.Unavailable == "" && l.Sent > 0 && on(p.LoadRegression) {
		if opts.ErrorRate > 0 {
			out = append(out, loadScope(loadErrorRate, opts))
		}
		for _, route := range l.Routes {
			if opts.P95Increase > 0 && route.Compared && route.Sent > 0 {
				out = append(out, loadScope(route.Route, opts))
			}
		}
	}
	if r.Coverage != nil && on(p.Coverage) && p.CoverageMinRatio > 0 {
		out = append(out, coverageScope(opts))
	}
	if r.Egress != nil && on(p.EgressSurprise) {
		out = append(out, lookedEgress)
	}
	if m := r.Migration; m != nil && m.Tool != "" && !m.Interrupted {
		for rule, on := range map[string]bool{
			"migration_failed":  on(p.MigrationFailed),
			"migration_rewrite": on(p.MigrationRewrite),
			"migration_lock":    p.LockWarnMS > 0 || p.LockFailMS > 0,
		} {
			if on {
				out = append(out, lookedMigration+rule)
			}
		}
	}
	if r.Chaos != nil && on(p.ChaosFailure) {
		for _, f := range r.Chaos.Faults {
			if !r.provedFault(f) {
				continue
			}
			out = append(out, lookedChaos+f.Name)
			if len(f.Invariants) > 0 {
				out = append(out, lookedChaos+f.Name+lookedInvariants)
			}
		}
	}
	slices.Sort(out)
	return out
}

// provedFault is whether anybody looked at what the database had after a fault.
// That a fault went in says only that something was broken on purpose.
func (r Run) provedFault(f ChaosFault) bool {
	if !f.Injected || f.Error != "" || f.Recovery == nil {
		return false
	}
	return !slices.ContainsFunc(r.Findings, func(x Finding) bool {
		if !strings.HasPrefix(x.Rule, "chaos.") || !couldNotLook(x) {
			return false
		}
		// One that went wrong on its way in or stayed in reaches every other.
		return x.Where == "fault "+f.Name || x.Rule == "chaos.fault.refused" || x.Rule == "chaos.fault.not_undone"
	})
}

// clipped is a sentence short enough for a history.
func clipped(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 280 {
		return string(r[:279]) + "\u2026"
	}
	return s
}

// Compare puts the control plane's answer into the run. It changes no level and
// no verdict: a problem that was already there still stops a merge when the
// policy says that it does.
func (r *Run) Compare(h History, c *Comparison) {
	if c == nil || c.Base == nil {
		return
	}
	r.Compared = c
	r.Since = map[string]string{}
	several := map[string][]HistoryCheck{}
	for _, check := range h.Checks {
		if check.Of == nil {
			r.Since[check.Key] = c.sentence(check.Key)
			continue
		}
		key := sinceKey(*check.Of)
		several[key] = append(several[key], check)
	}
	for key, checks := range several {
		r.Since[key] = c.sentences(checks)
	}
}

// maxPlaces is how many places one sentence names before it counts the rest.
const maxPlaces = 5

// sentences is what is said about one finding, which can name several hosts or
// columns. When they do not agree, each answer names the ones it is about.
func (c *Comparison) sentences(checks []HistoryCheck) string {
	var order []string
	places := map[string][]string{}
	for _, check := range checks {
		said := c.sentence(check.Key)
		// A past run may have missed a problem both copies showed today.
		if check.Of.NewHere || check.Of.Older && c.Relations[check.Key] != "known" {
			said = ""
		} else if check.Of.Uncompared && c.Relations[check.Key] == "known" {
			did := " This service already crashed "
			if check.Name == "service.stopped" {
				did = " This service already stopped "
			}
			said = strings.Replace(said, " Already ", did, 1) + " Whether for the same reason was not compared."
		}
		if _, seen := places[said]; !seen {
			order = append(order, said)
		}
		places[said] = append(places[said], check.Place)
	}
	if len(order) == 1 {
		return order[0]
	}
	var b strings.Builder
	for _, said := range order {
		if said == "" {
			said = " Cannot tell."
			places[said] = places[""]
		}
		names := make([]string, 0, maxPlaces+1)
		for i, p := range places[said] {
			if i == maxPlaces {
				names = append(names, "and "+plural(len(places[said])-maxPlaces, "other", "others"))
				break
			}
			names = append(names, codeSpan(p))
		}
		b.WriteString(strings.TrimSuffix(said, ".") + " (" + strings.Join(names, ", ") + ").")
	}
	return b.String()
}

// sinceKey finds a finding again in a copy of the run, such as the one that
// Redacted makes.
func sinceKey(f Finding) string {
	return strings.Join([]string{historyFinding, f.Rule, f.Where, f.Title, f.Detail}, "\n")
}

// where names the run that had the last answer about a check. A branch that has
// no run of its own is never said to have or not to have anything: what is known
// is what a pull request merged into it was checked as.
func (c *Comparison) where(key string) (run string, last bool) {
	at, older := c.Decided[key]
	branch := codeSpan(c.Base.Branch)
	switch {
	case c.Base.Source != "merged" && !older:
		return branch, true
	case c.Base.Source != "merged":
		return branch + " at " + codeSpan(short(at.Commit)), false
	case !older:
		return "pull request #" + strconv.Itoa(c.Base.PullRequest) + ", the last one merged into " + branch, true
	}
	return "pull request #" + strconv.Itoa(at.PullRequest) + ", merged into " + branch, false
}

func (c *Comparison) sentence(key string) string {
	run, last := c.where(key)
	merged := c.Base.Source == "merged"
	looked := ""
	if !last {
		looked = ", the last run that looked"
	}
	switch c.Relations[key] {
	case "new":
		if merged {
			return " Not in " + run + looked + "."
		}
		if last {
			return " New: " + run + " does not have it."
		}
		return " New: not on " + run + looked + "."
	case "known":
		if merged {
			return " Already in " + run + looked + "."
		}
		return " Already on " + run + looked + "."
	case "worse":
		if merged {
			return " Comes and goes in " + run + looked + ", and fails every time here."
		}
		if last {
			return " Comes and goes on " + run + ", fails every time here."
		}
		return " Comes and goes on " + run + looked + ", and fails every time here."
	case "returned":
		if merged {
			return " Back again: not in " + run + looked + ", and in one merged before it."
		}
		return " Back again: not on " + run + looked + ", and there before."
	}
	return ""
}

func (r Run) sinceFinding(f Finding) string { return r.Since[sinceKey(f)] }

func (r Run) sinceCheck(kind, name string) string { return r.Since[HistoryKey(kind, name)] }

// maxFixed is how many fixed problems are named before the rest are counted.
const maxFixed = 10

// fixedSection is what the base branch has and this run looked for and did not
// find.
func (r Run) fixedSection() string {
	c := r.Compared
	if c == nil || c.Base == nil || len(c.Fixed) == 0 {
		return ""
	}
	var b strings.Builder
	if c.Base.Source == "merged" {
		run, _ := c.where("")
		b.WriteString("**Gone now, and there in " + run + "**\n\n")
	} else {
		b.WriteString("**Fixed since " + codeSpan(c.Base.Branch) + "**\n\n")
	}
	for i, f := range c.Fixed {
		if i == maxFixed {
			b.WriteString("- and " + plural(len(c.Fixed)-maxFixed, "other", "others") + "\n")
			break
		}
		b.WriteString("- " + checkName(f))
		if run, last := c.where(f.Key); !last {
			b.WriteString(", last seen in " + run)
		}
		b.WriteString("\n")
	}
	return b.String() + "\n"
}

func checkName(c NamedCheck) string {
	if c.Kind != historyFinding || c.Title == "" {
		return prose(sentenceCase(c.Kind)) + " " + codeSpan(c.Name)
	}
	return prose(c.Title) + " " + codeSpan(c.Name)
}

func sentenceCase(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// comparedSection says what "new" and "already" mean in this report.
func (r Run) comparedSection() string {
	c := r.Compared
	if c == nil || c.Base == nil {
		return ""
	}
	quiet := ""
	if n := len(c.Quiet); n > 0 {
		names := make([]string, 0, maxFixed)
		for _, q := range c.Quiet[:min(n, maxFixed)] {
			names = append(names, checkName(q))
		}
		quiet = " Did not fail this time, and comes and goes there: " + strings.Join(names, ", ")
		if n > maxFixed {
			quiet += ", and " + plural(n-maxFixed, "other", "others")
		}
		quiet += ". One good run does not show that it is fixed."
	}
	if c.Base.Source == "merged" {
		run, _ := c.where("")
		return "Compared with " + run + ". " + codeSpan(c.Base.Branch) + " has no run of its own." + quiet + "\n\n"
	}
	at := ""
	if c.Base.Commit != "" {
		at = " at " + codeSpan(short(c.Base.Commit))
	}
	return "Compared with the last finished run of " + codeSpan(c.Base.Branch) + at + "." + quiet + "\n\n"
}
