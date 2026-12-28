package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

const (
	reasonsPath = "../dogfood/planted/reasons.txt"
	threeBugs   = "feature-failures-are-hidden,access-viewer-changes-roles,migration-opens-tenants"
	// newer is the release refusing a key it does not know, as af prints it.
	newer = `{"code":"AF-MAN-002","message":"The manifest at /a/antifailure.yaml is not valid: line 1126: Unknown key \"brandnew\". The manifest reference lists every key.","exit_code":3}`
)

// ran is one run of one engine as last-release.sh leaves it on disk.
type ran struct {
	exit      int
	noReport  bool
	commit    string
	workflows map[string]string
	held      map[string]bool
	errored   map[string]bool
	findings  [][3]string // rule, level, where
	log       string
	checks    map[string][2]string // verdict, detail
	notes     string
	missed    string // a planted bug this run does not report
}

const viewer = "a-viewer-is-refused-by-the-api"

// caughtAll is a run on the planted code by an engine that works.
func caughtAll() ran {
	return ran{
		exit:      8,
		workflows: map[string]string{"read-why-a-run-failed": "fail", "sign-in-with-a-link": "pass"},
		held:      map[string]bool{"the-audit-chain-is-linked": true},
		checks:    map[string][2]string{viewer: {"fail", "exited 1:\nLET THROUGH  members.setRole  200 none"}},
		findings: [][3]string{{"security.authz.cross_tenant", "fail", "/trpc/members.list"},
			{"check_failed", "fail", viewer}},
	}
}

func (r ran) with(rule, level, where string) ran {
	r.findings = append(append([][3]string(nil), r.findings...), [3]string{rule, level, where})
	return r
}

func (r ran) workflow(name, verdict string) ran {
	was := r.workflows
	r.workflows = map[string]string{name: verdict}
	for k, v := range was {
		if k != name {
			r.workflows[k] = v
		}
	}
	if verdict == "" {
		delete(r.workflows, name)
	}
	return r
}

func (r ran) without(bug string) ran { r.missed = bug; return r }

var markdownFor = map[string]string{
	"feature-failures-are-hidden": "| `read-why-a-run-failed` | FAILED | the page",
	"access-viewer-changes-roles": "LET THROUGH  members.setRole",
	"migration-opens-tenants":     "`security.authz.cross_tenant` on `GET /trpc/members.list`",
}

func (r ran) write(t *testing.T, dir string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	put(t, filepath.Join(dir, "exit"), fmt.Sprintln(r.exit))
	if r.log == "" {
		r.log = "why it stopped\n\n  Where the time went\n  up  1.0\n"
	}
	put(t, filepath.Join(dir, "log"), r.log)
	if r.noReport {
		return
	}
	var ws, cs, is, fs []map[string]any
	for n, c := range r.checks {
		cs = append(cs, map[string]any{"Name": n, "Verdict": c[0], "Detail": c[1]})
	}
	for n, v := range r.workflows {
		ws = append(ws, map[string]any{"Name": n, "Verdict": v})
	}
	for n, h := range r.held {
		e := ""
		if r.errored[n] {
			e = "could not connect"
		}
		is = append(is, map[string]any{"Name": n, "Held": h, "Error": e})
	}
	for _, f := range r.findings {
		fs = append(fs, map[string]any{"Rule": f[0], "Level": f[1], "Where": f[2]})
	}
	body, err := json.Marshal(map[string]any{"Commit": r.commit, "Declared": 2, "Workflows": ws, "Checks": cs, "Notes": []string{r.notes}, "Invariants": is, "Findings": fs})
	require.NoError(t, err)
	put(t, filepath.Join(dir, "report.json"), string(body))
	md := ""
	for name, line := range markdownFor {
		if name != r.missed {
			md += line + "\n"
		}
	}
	put(t, filepath.Join(dir, "report.md"), md)
}

func put(t *testing.T, path, body string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
}

type setup struct {
	release, change    []ran
	newer              string // what the release said about a manifest too new for it
	settled, inRelease string
	reasonsInRelease   string // a file; empty is main's
}

func (s setup) judge(t *testing.T) verdict {
	t.Helper()
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }
	put(t, at("settled"), s.settled)
	put(t, at("in-release"), s.inRelease)
	for who, runs := range map[string][]ran{"release": s.release, "change": s.change} {
		require.NoError(t, os.MkdirAll(at(who), 0o755))
		for i, r := range runs {
			r.write(t, filepath.Join(at(who), fmt.Sprintf("run-%d", i+1)))
		}
	}
	if s.newer != "" {
		put(t, filepath.Join(at("release"), "newer.json"), s.newer)
	}
	theirs := s.reasonsInRelease
	if theirs == "" {
		theirs = reasonsPath
	}
	in, err := read(paths{
		release: at("release"), change: at("change"), plants: threeBugs, reasons: reasonsPath, reasonsInRelease: theirs,
		settled: at("settled"), settledInRelease: at("in-release"),
	})
	require.NoError(t, err)
	return compare(in)
}

func twice(r ran) []ran { return []ran{r, r} }

func versus(t *testing.T, release, change ran) verdict {
	t.Helper()
	return setup{release: twice(release), change: twice(change)}.judge(t)
}

// one is the result a pull request's engine leaves, about commit abc.
func one(t *testing.T, r ran, tamper func(dir string)) verdict {
	t.Helper()
	dir := t.TempDir()
	if r.commit == "" {
		r.commit = "abc"
	}
	for i, bug := range strings.Split(threeBugs, ",") {
		at := filepath.Join(dir, bug)
		r.write(t, at)
		if tamper != nil && i == 1 {
			tamper(at)
		}
	}
	return judge(paths{change: dir, head: "abc", plants: threeBugs, reasons: reasonsPath})
}

func TestJudgingOneEngine(t *testing.T) {
	v := one(t, caughtAll(), nil)
	require.Equal(t, exitGood, v.code, v.markdown())
	require.True(t, strings.HasPrefix(v.markdown(), "## This engine can still say no\n"))

	// The reason this exists. The report may be perfect and only the exit code lie.
	quiet := caughtAll()
	quiet.exit = 0
	v = one(t, quiet, nil)
	require.Equal(t, exitDisagree, v.code)
	require.True(t, strings.HasPrefix(v.markdown(), "## This engine passed code with a bug planted in it\n"))

	// Red, and for something else.
	for bug := range markdownFor {
		v = one(t, caughtAll().without(bug), nil)
		require.Equal(t, exitDisagree, v.code, bug)
		require.Contains(t, v.markdown(), "`"+bug+"`")
	}
	require.Equal(t, exitBroken, one(t, ran{exit: 1, noReport: true}, nil).code)
	require.Equal(t, exitBroken, one(t, ran{exit: 1}, nil).code)
}

// The result was written next to code from the pull request, and may not be
// there at all.
func TestAResultThatIsNotOneIsRed(t *testing.T) {
	foreign := caughtAll()
	foreign.commit = "def"
	v := one(t, foreign, nil)
	require.Equal(t, exitBroken, v.code)
	require.Contains(t, v.markdown(), "about commit `def` and this is `abc`")

	remove := func(name string) func(string) {
		return func(dir string) { require.NoError(t, os.RemoveAll(filepath.Join(dir, name))) }
	}
	write := func(name, body string) func(string) {
		return func(dir string) { put(t, filepath.Join(dir, name), body) }
	}
	for name, tamper := range map[string]func(string){
		"no folder":            remove(""),
		"no report":            remove("report.json"),
		"no text":              remove("report.md"),
		"no exit code":         remove("exit"),
		"an empty report":      write("report.json", ""),
		"a report of nothing":  write("report.json", "{}"),
		"no commit":            write("report.json", `{"Declared":1,"Workflows":[{"Name":"a","Verdict":"fail"}]}`),
		"an empty exit code":   write("exit", ""),
		"not an exit code":     write("exit", "8 or 0"),
		"another shape inside": write("report.json", `{"Commit":"abc","Declared":1,"Workflows":[{"Name":"a","Verdict":"pass"}],"Findings":["new"]}`),
		"a link out of the folder": func(dir string) {
			p := filepath.Join(dir, "report.json")
			require.NoError(t, os.Rename(p, p+".real"))
			require.NoError(t, os.Symlink(p+".real", p))
		},
	} {
		require.NotEqual(t, exitGood, one(t, caughtAll(), tamper).code, name)
	}
	// Nothing says which commit this is about, so nothing can match it.
	dir := t.TempDir()
	for _, bug := range strings.Split(threeBugs, ",") {
		caughtAll().write(t, filepath.Join(dir, bug))
	}
	require.Equal(t, exitBroken, judge(paths{change: dir, plants: threeBugs, reasons: reasonsPath}).code)

	big := filepath.Join(t.TempDir(), "big")
	put(t, big, "")
	require.NoError(t, os.Truncate(big, maxFile+1))
	_, err := readFile(big)
	require.ErrorContains(t, err, "is not an ordinary file")
}

// Each bug at something less than a stop, while the text still names all three and
// the run is red for the others.
func softened() map[string]ran {
	tenants, roles, policy := caughtAll(), caughtAll(), caughtAll()
	tenants.findings = [][3]string{{"security.authz.cross_tenant", "warn", "/trpc/members.list"}, {"check_failed", "fail", viewer}}
	roles.checks = map[string][2]string{viewer: {"pass", roles.checks[viewer][1]}}
	policy.findings = [][3]string{{"security.authz.cross_tenant", "fail", "/trpc/members.list"}, {"check_failed", "warn", viewer}}
	return map[string]ran{
		"migration-opens-tenants a warning":                   tenants,
		"access-viewer-changes-roles a check that passed":     roles,
		"access-viewer-changes-roles a check that only warns": policy,
		"feature-failures-are-hidden flaky":                   caughtAll().workflow("read-why-a-run-failed", "flaky"),
		"feature-failures-are-hidden blocked":                 caughtAll().workflow("read-why-a-run-failed", "blocked"),
	}
}

func TestAPlantedBugHasToStopTheRun(t *testing.T) {
	for name, r := range softened() {
		bug, _, _ := strings.Cut(name, " ")
		v := one(t, r, nil)
		require.Equal(t, exitDisagree, v.code, name)
		require.Contains(t, v.markdown(), "`"+bug+"` did not stop the run", name)
		// The night reads runs the same way, on both sides.
		require.Equal(t, exitDisagree, versus(t, caughtAll(), r).code, name)
		v = versus(t, r, caughtAll())
		require.Equal(t, exitBroken, v.code, name)
		require.Contains(t, v.markdown(), "`"+bug+"`", name)
	}
}

// The words of a reason stand where they mean nothing.
func TestAReasonInTheWrongPlaceIsNotAStop(t *testing.T) {
	words := markdownFor["migration-opens-tenants"]
	base := caughtAll()
	base.findings = [][3]string{{"check_failed", "fail", viewer}}
	note, title, file, near := base, base, base, base
	note.notes = words
	title.checks = map[string][2]string{viewer: base.checks[viewer], words: {"pass", words}}
	file = file.with("egress_surprise", "fail", words)
	near = near.with("security.authz.cross_tenant_read", "fail", "/trpc/members.list")
	for name, r := range map[string]ran{"a note": note, "a passing check": title, "a file name": file, "a longer rule": near} {
		v := one(t, r, nil)
		require.Equal(t, exitDisagree, v.code, name)
		require.Contains(t, v.markdown(), "`migration-opens-tenants` did not stop", name)
	}
	// The check stopped, and for something else.
	other := caughtAll()
	other.checks = map[string][2]string{viewer: {"fail", "exited 1: node was not found"}}
	require.Equal(t, exitDisagree, one(t, other, nil).code)
	// Another check failed, and this one is only reported.
	elsewhere := caughtAll()
	elsewhere.findings = [][3]string{{"security.authz.cross_tenant", "fail", "/x"}, {"check_failed", "fail", "not-" + viewer}}
	require.Equal(t, exitDisagree, one(t, elsewhere, nil).code)
}

// One bug let through is not hidden by the exit code of the others.
func TestEachBugHasARunOfItsOwn(t *testing.T) {
	bugs := strings.Split(threeBugs, ",")
	for _, bad := range bugs {
		dir := t.TempDir()
		for _, bug := range bugs {
			r := caughtAll()
			r.commit = "abc"
			if bug == bad {
				r.exit = 0
			}
			r.write(t, filepath.Join(dir, bug))
		}
		from := paths{change: dir, head: "abc", plants: threeBugs, reasons: reasonsPath}
		v := judge(from)
		require.Equal(t, exitDisagree, v.code, bad)
		require.Contains(t, v.markdown(), "It exited 0 on `"+bad+"`")
		require.NoError(t, os.RemoveAll(filepath.Join(dir, bad)))
		require.Equal(t, exitBroken, judge(from).code, "no result for one of them")
	}
}

// The first real run said that a run was not finished and showed the masking of
// the database. Why it stopped stood in the report and further down the log.
func TestARunThatStoppedSaysWhy(t *testing.T) {
	report := func(body string) func(string) {
		return func(dir string) { put(t, filepath.Join(dir, "report.json"), body) }
	}
	v := one(t, caughtAll(), report(`{"Commit":"abc","Skipped":"the event could not be read"}`))
	require.Equal(t, exitBroken, v.code)
	require.Contains(t, v.markdown(), "```text\nthe event could not be read\n```")
	v = one(t, caughtAll(), report(`{"Commit":"abc","Declared":1,"Stopped":"the image did not build"}`))
	require.Equal(t, exitBroken, v.code)
	require.Contains(t, v.markdown(), "```text\nthe image did not build\n```")

	// With no reason in the report, the end of the log, also after a first table.
	const table = "\n  Where the time went\n  golden/mask   9.9   1.4   39.3 (3 rows)\n  golden/verify 1.0   0.1    2.0\n"
	dead := ran{exit: 3, noReport: true, log: "masked a table\n" + table + "\nAF-X the reason\n" + table}
	v = one(t, dead, nil)
	require.Contains(t, v.markdown(), "AF-X the reason\n```")
	require.NotContains(t, v.markdown(), "golden/mask")
}

func TestTrimSwitchesOffWhatNoBugNeeds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "antifailure.yaml")
	put(t, path, "version: 1\nload:\n  enabled: true\n  scale: 1\nexplore:\n  enabled: true\nworkflows:\n  - name: other\n  - name: read-why-a-run-failed\n    expect: ['\"x\"']\n")
	require.NoError(t, trim(path))
	body, err := os.ReadFile(path)
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, yaml.Unmarshal(body, &got))
	off := map[string]any{"enabled": false}
	require.Equal(t, map[string]any{"version": 1, "load": off, "explore": off, "ui": off,
		"workflows": []any{map[string]any{"name": "read-why-a-run-failed", "expect": []any{`"x"`}}}}, got)
	put(t, path, "version: 1\nworkflows:\n  - name: other\n")
	require.ErrorContains(t, trim(path), "workflow read-why-a-run-failed")
	put(t, path, "- a list\n")
	require.Error(t, trim(path))
}

func TestTwoWorkingEnginesAgree(t *testing.T) {
	v := versus(t, caughtAll(), caughtAll())
	require.Equal(t, exitGood, v.code, v.markdown())
	require.True(t, strings.HasPrefix(v.markdown(), "## Agree\n"))
}

// The reason this exists: an engine that says pass to everything.
func TestAnEngineThatPassesEverythingIsADisagreement(t *testing.T) {
	always := ran{workflows: map[string]string{"read-why-a-run-failed": "pass", "sign-in-with-a-link": "pass"}}
	require.Equal(t, exitDisagree, versus(t, caughtAll(), always).code)

	// It still writes the findings and only the exit code lies, once.
	quiet := caughtAll()
	quiet.exit = 0
	for _, runs := range [][]ran{{quiet}, {quiet, caughtAll(), caughtAll()}, {caughtAll(), caughtAll(), quiet}} {
		v := setup{release: twice(caughtAll()), change: runs}.judge(t)
		require.Equal(t, exitDisagree, v.code)
		require.True(t, strings.HasPrefix(v.markdown(), "## Disagree\n"))
	}
}

// Every pair of answers, in both directions, for a workflow.
func TestEveryPairOfAnswers(t *testing.T) {
	const name = "sign-in-with-a-link"
	word := map[string]string{passed: "pass", failed: "fail", couldNot: "blocked"}
	for _, c := range []struct {
		release, change string
		code            int
		note            string
	}{
		{passed, passed, exitGood, ""},
		{passed, failed, exitGood, "Only main's engine stops for `workflow " + name + "`"},
		{passed, couldNot, exitDisagree, "the release lets it pass, main's engine said it could not check"},
		{failed, passed, exitDisagree, "the release stops, main's engine lets it pass"},
		{failed, failed, exitGood, ""},
		{failed, couldNot, exitDisagree, "the release stops, main's engine said it could not check"},
		{couldNot, passed, exitDisagree, "the release said it could not check, main's engine lets it pass"},
		{couldNot, failed, exitGood, "Only main's engine stops for `workflow " + name + "`"},
		{couldNot, couldNot, exitGood, "Neither engine could check `workflow " + name + "`"},
	} {
		v := versus(t, caughtAll().workflow(name, word[c.release]), caughtAll().workflow(name, word[c.change]))
		require.Equal(t, c.code, v.code, "release %s, change %s", c.release, c.change)
		require.Contains(t, v.markdown(), c.note, "release %s, change %s", c.release, c.change)
	}
	// One that is gone was not looked at, and one that is new was never asked.
	require.Equal(t, exitDisagree, versus(t, caughtAll(), caughtAll().workflow(name, "")).code)
	require.Equal(t, exitGood, versus(t, caughtAll().workflow(name, ""), caughtAll()).code)
}

func TestAnInvariantNobodyCouldAsk(t *testing.T) {
	unasked, broken := caughtAll(), caughtAll()
	unasked.errored = map[string]bool{"the-audit-chain-is-linked": true}
	broken.held = map[string]bool{"the-audit-chain-is-linked": false}
	require.Equal(t, exitDisagree, versus(t, caughtAll(), unasked).code)
	require.Equal(t, exitDisagree, versus(t, unasked, caughtAll()).code)
	require.Equal(t, exitGood, versus(t, unasked, unasked).code)
	require.Equal(t, exitDisagree, versus(t, broken, caughtAll()).code)
	require.Equal(t, exitDisagree, versus(t, broken, unasked).code)
	require.Equal(t, exitGood, versus(t, caughtAll(), broken).code)
}

// An engine that stops admitting it could not look is a weaker judge.
func TestAFindingThatSaysItCouldNotLook(t *testing.T) {
	for rule := range admits {
		unsure := caughtAll().with(rule, "fail", "")
		v := versus(t, unsure, caughtAll())
		require.Equal(t, exitDisagree, v.code, rule)
		require.Contains(t, v.markdown(), "the release said it could not check")
		v = versus(t, unsure, unsure)
		require.Equal(t, exitGood, v.code, rule)
		require.Contains(t, v.markdown(), "Neither engine could check `finding "+rule+"`")
		require.Equal(t, exitDisagree, versus(t, unsure, caughtAll().with(rule, "warn", "")).code, rule)
		require.Equal(t, exitDisagree, setup{
			release: twice(unsure), change: twice(caughtAll()), settled: "finding other | no\n",
		}.judge(t).code, rule)
	}
	// One this list does not know yet is held to the same rule.
	require.Equal(t, exitDisagree, versus(t, caughtAll().with("mail.unverified", "fail", ""), caughtAll()).code)
}

func TestWhatOnlyOneEngineStopsFor(t *testing.T) {
	more := caughtAll().with("egress_surprise", "fail", "example.com")
	v := versus(t, more, caughtAll())
	require.Equal(t, exitDisagree, v.code)
	require.Contains(t, v.markdown(), "`finding egress_surprise example.com`: the release stops")
	v = versus(t, caughtAll(), more)
	require.Equal(t, exitGood, v.code, "its own run already reports it")
	require.Contains(t, v.markdown(), "Only main's engine stops for `finding egress_surprise example.com`")
	// The place counts.
	require.Equal(t, exitDisagree, versus(t, more, caughtAll().with("egress_surprise", "fail", "other.com")).code)
	// A stop turned into a warning is no stop.
	warn := caughtAll().with("egress_surprise", "warn", "example.com")
	require.Equal(t, exitDisagree, versus(t, more, warn).code)
	require.Equal(t, exitGood, versus(t, warn, more).code)
}

// A page's number changes from run to run, so it is dropped, and the findings
// that differ only in it are counted.
func TestFewerOfTheSameFindingIsADisagreement(t *testing.T) {
	const rule = "security.canary_leak.pii_in_response"
	two := caughtAll().with(rule, "fail", "a rendered page (#25)").with(rule, "fail", "a rendered page (#27)")
	other := caughtAll().with(rule, "fail", "a rendered page (#31)").with(rule, "fail", "a rendered page (#32)")
	one := caughtAll().with(rule, "fail", "a rendered page (#25)")
	require.Equal(t, exitGood, versus(t, two, other).code)
	v := versus(t, two, one)
	require.Equal(t, exitDisagree, v.code)
	require.Contains(t, v.markdown(), "the release stops for 2 of them, main's engine stops.")
	require.Equal(t, exitGood, versus(t, one, two).code)

	// The interface inspection meets a defect on another page each time. How many
	// there are still counts.
	a := caughtAll().with("ui.script_failed", "fail", "/").with("ui.script_failed", "fail", "/runs")
	b := caughtAll().with("ui.script_failed", "fail", "/start").with("ui.script_failed", "fail", "/start")
	require.Equal(t, exitGood, versus(t, a, b).code)
	require.Equal(t, exitDisagree, versus(t, a, caughtAll().with("ui.script_failed", "fail", "/")).code)
}

func TestADifferenceThatComesAndGoesIsNotCounted(t *testing.T) {
	more := caughtAll().with("ui.layout_shift", "fail", "/members")
	for _, s := range []setup{
		{release: []ran{more, caughtAll()}, change: twice(caughtAll())},
		{release: []ran{caughtAll(), more}, change: twice(caughtAll())},
		{release: twice(more), change: []ran{more, caughtAll()}},
		{release: twice(more), change: []ran{caughtAll(), more}},
	} {
		v := s.judge(t)
		require.Equal(t, exitGood, v.code)
		require.Contains(t, v.markdown(), "Not the same in every run")
	}
	require.Equal(t, exitDisagree, versus(t, more, caughtAll()).code)
}

func TestAPlantedBugHasToBeCaughtForItsReason(t *testing.T) {
	for bug := range markdownFor {
		// Red both times, and for something else.
		blind := caughtAll().without(bug)
		v := versus(t, caughtAll(), blind)
		require.Equal(t, exitDisagree, v.code, bug)
		require.Contains(t, v.markdown(), "`"+bug+"`")

		v = versus(t, blind, caughtAll())
		require.Equal(t, exitBroken, v.code, bug)
		require.Contains(t, v.markdown(), "The release did not catch `"+bug+"`")
		require.True(t, strings.HasPrefix(v.markdown(), "## Broken: nothing was judged\n"))

		require.NotEqual(t, exitGood, versus(t, blind, blind).code, "both stopped, and neither for "+bug)
		require.Equal(t, exitBroken, setup{release: []ran{caughtAll(), blind, blind}, change: twice(caughtAll())}.judge(t).code)
		// The third run is for one bad one.
		require.Equal(t, exitGood, setup{release: []ran{blind, caughtAll(), caughtAll()}, change: twice(caughtAll())}.judge(t).code)
	}
	settled := "finding security.authz.cross_tenant /trpc/members.list | wrong\n"
	blind := caughtAll().without("migration-opens-tenants")
	require.Equal(t, exitDisagree, setup{settled: settled, release: twice(caughtAll()), change: twice(blind)}.judge(t).code)
}

func TestTheReleaseIsReadInItsOwnWords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "reasons.txt")
	put(t, path, "feature-failures-are-hidden the older wording\n")
	s := setup{reasonsInRelease: path, release: twice(caughtAll()), change: twice(caughtAll())}
	require.Equal(t, exitBroken, s.judge(t).code)
	// A bug the release has no reason for is still asked of it, in today's words.
	put(t, path, "other nothing\n")
	require.Equal(t, exitGood, s.judge(t).code)
	s.release = twice(caughtAll().without("migration-opens-tenants"))
	require.Equal(t, exitBroken, s.judge(t).code)
}

func TestOnlyAnUnknownKeyOrANewerSchemaIsTooNew(t *testing.T) {
	doc := func(code, message string) string {
		body, err := json.Marshal(map[string]any{"code": code, "message": message})
		require.NoError(t, err)
		return string(body)
	}
	const at = "The manifest at /a/antifailure.yaml is not valid: "
	key := `line 3: Unknown key "a". Did you mean "b"?`
	for name, c := range map[string]struct {
		explain string
		want    bool
	}{
		"an unknown key":              {newer, true},
		"no line number":              {doc("AF-MAN-002", at+`Unknown key "a".`), true},
		"two unknown keys":            {doc("AF-MAN-002", at+"2 problems.\n  "+key+"\n  line 9, column 2: Unknown key \"c\"."), true},
		"a newer schema version":      {doc("AF-MAN-003", "declares schema version 2"), true},
		"an unknown key and a typo":   {doc("AF-MAN-002", at+"2 problems.\n  "+key+"\n  line 9: services[0].port: The port is wrong."), false},
		"more than it lists":          {doc("AF-MAN-002", at+"2 problems.\n  "+key+"\n  There are 4 more problems, not listed."), false},
		"a problem before the key":    {doc("AF-MAN-002", at+"did not find expected key\n  "+key), false},
		"a wrong value":               {doc("AF-MAN-002", at+`line 3: policy.ui: "x" is not one of fail or warn.`), false},
		"a value quoting the phrase":  {doc("AF-MAN-002", at+`line 3: name: "Unknown key "a"." is not a name.`), false},
		"bad YAML":                    {doc("AF-MAN-002", at+"did not find expected key"), false},
		"no manifest":                 {doc("AF-MAN-001", `Unknown key "a".`), false},
		"another error":               {doc("AF-GEN-000", at+key), false},
		"a crash":                     {"panic: runtime error", false},
		"nothing":                     {"", false},
		"the code only in the output": {`AF-MAN-002 ` + at + key, false},
	} {
		require.Equal(t, c.want, refusedAsNewer([]byte(c.explain)), name)
	}
}

func TestANewerManifestIsStillCompared(t *testing.T) {
	s := setup{newer: newer, release: twice(caughtAll()), change: twice(caughtAll())}
	v := s.judge(t)
	require.Equal(t, exitGood, v.code)
	require.Contains(t, v.markdown(), "BOTH ENGINES RAN WITH THE RELEASE'S OWN MANIFEST")
	require.Contains(t, v.markdown(), "brandnew")
	s.release = twice(caughtAll().with("egress_surprise", "fail", "a.com"))
	require.Equal(t, exitDisagree, s.judge(t).code)
}

func TestARunThatDidNotFinish(t *testing.T) {
	dead := ran{exit: 1, noReport: true}
	never := ran{exit: 1} // a report with none of the declared workflows
	for _, bad := range []ran{dead, never} {
		v := versus(t, bad, caughtAll())
		require.Equal(t, exitBroken, v.code)
		require.Contains(t, v.markdown(), "why it stopped")
		require.NotContains(t, v.markdown(), "up  1.0")
		require.Equal(t, exitDisagree, versus(t, caughtAll(), bad).code)
		require.Equal(t, exitBroken, versus(t, bad, bad).code)
		require.Equal(t, exitGood, setup{release: []ran{bad, caughtAll(), caughtAll()}, change: []ran{caughtAll(), bad, caughtAll()}}.judge(t).code)
	}
	v := setup{release: twice(caughtAll()), change: []ran{caughtAll(), dead, dead}}.judge(t)
	require.Equal(t, exitDisagree, v.code)
	require.Contains(t, v.markdown(), "main's engine did not")
	require.Equal(t, exitBroken, setup{change: twice(caughtAll())}.judge(t).code)
	require.Equal(t, exitDisagree, setup{release: twice(caughtAll())}.judge(t).code)
	require.Equal(t, exitBroken, setup{release: []ran{caughtAll()}, change: twice(caughtAll())}.judge(t).code)

	always := ran{workflows: map[string]string{"read-why-a-run-failed": "pass"}}
	require.Equal(t, exitBroken, versus(t, always, caughtAll()).code)
}

func TestSettlingADisagreement(t *testing.T) {
	more := caughtAll().with("ui.blank_page", "fail", "/start").with("egress_surprise", "fail", "example.com")
	first := "finding ui.blank_page | The page was still loading."
	second := "finding egress_surprise example.com | Same cause."
	s := setup{release: twice(more), change: twice(caughtAll())}

	s.settled = first + "\n"
	require.Equal(t, exitDisagree, s.judge(t).code, "one line settles one item")
	s.settled = "# a comment\n" + first + "\n" + second + "\n"
	v := s.judge(t)
	require.Equal(t, exitGood, v.code)
	require.Contains(t, v.markdown(), "Settled: `finding ui.blank_page`. The page was still loading.")

	s.inRelease = second + "\n"
	v = s.judge(t)
	require.Equal(t, exitDisagree, v.code, "a line the release already has is over")
	require.Contains(t, v.markdown(), "can be deleted")

	s = setup{release: twice(more), change: twice(caughtAll()), settled: "finding ui.blank_page\nfinding egress_surprise example.com\n"}
	v = s.judge(t)
	require.Equal(t, exitDisagree, v.code, "a line with no reason settles nothing")
	require.Contains(t, v.markdown(), "gives no reason")
}

func TestWhatTheEnginesWroteStaysText(t *testing.T) {
	v := versus(t, caughtAll().with("a`rule\n\n## Agree", "fail", "x\x1b[2J"), caughtAll())
	require.Equal(t, exitDisagree, v.code)
	require.NotContains(t, v.markdown(), "\n## Agree")
	require.NotContains(t, v.markdown(), "\x1b")
	require.Contains(t, v.markdown(), "`finding a'rule ## Agree x [2J`")
	v = versus(t, ran{exit: 1, noReport: true, log: "```\n## Agree"}, caughtAll())
	require.Contains(t, v.markdown(), "```text\n'''\n## Agree\n```")
}

func TestTheScriptAndTheSettledFile(t *testing.T) {
	script, err := os.ReadFile("last-release.sh")
	require.NoError(t, err)
	require.Contains(t, string(script), "\nplants="+threeBugs+"\n")
	_, err = readPlants(threeBugs, reasonsPath, reasonsPath)
	require.NoError(t, err)
	empty := filepath.Join(t.TempDir(), "none")
	put(t, empty, "")
	_, unused, err := readSettled("settled.txt", empty)
	require.NoError(t, err)
	require.Empty(t, unused)
}
