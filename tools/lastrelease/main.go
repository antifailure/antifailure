// Command lastrelease judges an engine on code with known bugs planted in it.
//
// Antifailure checks its own pull requests with the engine from the pull
// request. So a change that makes the engine pass everything would also pass
// itself, unless something the change cannot reach says otherwise.
//
//	lastrelease judge     on a pull request: did this engine stop, and did it
//	                      catch every planted bug for its written reason
//	lastrelease compare   every night on main: is main's engine weaker anywhere
//	                      than the last published one, on the same code
//
// The other three answer one question for last-release.sh.
//
//	lastrelease good      did the run in this folder catch every planted bug
//	lastrelease newer     did the release refuse a manifest only for being newer
//	lastrelease trim      switch off the parts of a manifest no planted bug needs
//
// What judge reads was written next to code from the pull request, so it is
// input and never instructions.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"gopkg.in/yaml.v3"
)

// The exit codes. Everything but good is red, and the first line says which.
const (
	exitGood     = 0
	exitDisagree = 1
	// exitBroken is a judgement that could not be made because something
	// failed.
	exitBroken = 2
)

// enough is how many good runs of each engine a comparison needs. One is not:
// a page that moved once is noise. On 2026-12-22 the same layout shift came and
// went between two runs of one engine on one commit.
const enough = 2

// maxFile is the most that is read of a file another machine wrote.
const maxFile = 32 << 20

func main() {
	fail := func(err error) {
		fmt.Fprintf(os.Stderr, "lastrelease: %v\n", err)
		os.Exit(exitBroken)
	}
	if len(os.Args) < 2 {
		fail(errors.New("judge, compare, good, newer or trim"))
	}
	var from paths
	set := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	set.StringVar(&from.change, "engine", "", "The folder with what the engine being judged left")
	set.StringVar(&from.release, "release", "", "The folder with what the release left")
	set.StringVar(&from.head, "head", "", "The commit the result has to be about")
	set.StringVar(&from.plants, "plants", "", "The planted bugs, separated by commas")
	set.StringVar(&from.reasons, "reasons", "", "What each planted bug has to be caught for")
	set.StringVar(&from.reasonsInRelease, "reasons-in-release", "", "The same file as the release has it, for the words the release uses")
	set.StringVar(&from.settled, "settled", "", "Settled disagreements")
	set.StringVar(&from.settledInRelease, "settled-in-release", "", "The same file as the release has it")
	file := set.String("file", "", "The one file or folder to look at")
	summary := set.String("summary", "", "Write the verdict here as Markdown")
	_ = set.Parse(os.Args[2:])

	var v verdict
	switch os.Args[1] {
	case "judge":
		v = judge(from)
	case "compare":
		in, err := read(from)
		if err != nil {
			v = v.broken(err.Error())
		} else {
			v = compare(in)
		}
	case "good":
		plants, err := readPlants(from.plants, from.reasons, from.reasons)
		if err != nil {
			fail(err)
		}
		r, err := readRun(*file)
		exitIf(err == nil && r.finished && r.exit != 0 && len(r.missed(plants, inBase)) == 0)
	case "newer":
		body, err := readFile(*file)
		exitIf(err == nil && refusedAsNewer(body))
	case "trim":
		if err := trim(*file); err != nil {
			fail(err)
		}
		return
	default:
		fail(fmt.Errorf("%q is not something this does", os.Args[1]))
	}
	text := v.markdown()
	// A runner obeys a line that starts with two colons, and this text quotes
	// what other machines wrote.
	fmt.Print(strings.ReplaceAll(text, "::", ": :"))
	if *summary != "" {
		if err := os.WriteFile(*summary, []byte(text), 0o644); err != nil {
			fail(err)
		}
	}
	os.Exit(v.code)
}

func exitIf(ok bool) {
	if ok {
		os.Exit(0)
	}
	os.Exit(1)
}

// judge says whether one engine stopped the planted bugs, each for its written
// reason. It is red unless it has read exactly that.
func judge(from paths) verdict {
	var v verdict
	plants, err := readPlants(from.plants, from.reasons, from.reasons)
	if err != nil {
		return v.broken(err.Error())
	}
	// One run for each bug, because they would share an exit code, and an engine
	// that lets one through would be red for another.
	for _, p := range plants {
		r, err := readRun(filepath.Join(from.change, p.name))
		if err != nil {
			return v.broken("There is no result to read for `" + p.name + "`: " + clean(err.Error()))
		}
		if r.exit == 0 {
			return v.red("This engine passed code with a bug planted in it", "It exited 0 on `"+p.name+"`.")
		}
		if !r.finished {
			return v.broken("This engine did not finish its run on `" + p.name + "`." + tail([]run{r}))
		}
		// A report about another commit says nothing about this one.
		if from.head == "" || r.commit != from.head {
			return v.broken(fmt.Sprintf("The report on `%s` is about commit `%s` and this is `%s`.", p.name, clean(r.commit), clean(from.head)))
		}
		if len(r.missed([]plant{p}, inBase)) > 0 {
			return v.red("This engine missed a planted bug",
				fmt.Sprintf("`%s` did not stop the run as `%s`, for its written reason.%s", p.name, p.blocks, tail([]run{r})))
		}
	}
	v.code, v.title = exitGood, "This engine can still say no"
	v.why = []string{fmt.Sprintf("It stopped %s, each in a run of its own and for the written reason.", count(len(plants), "planted bug"))}
	return v
}

// trim leaves of an antifailure.yaml what the planted bugs need. Load, exploring,
// the inspection of the interface and every workflow but one go, because none of
// them catches a planted bug and they are most of a run.
func trim(path string) error {
	body, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(body, &doc); err != nil {
		return err
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return fmt.Errorf("%s is not a manifest", path)
	}
	root := doc.Content[0]
	for _, name := range []string{"load", "explore", "ui"} {
		off := &yaml.Node{}
		if err := off.Encode(map[string]bool{"enabled": false}); err != nil {
			return err
		}
		at := -1
		for i := 0; i+1 < len(root.Content); i += 2 {
			if root.Content[i].Value == name {
				at = i + 1
			}
		}
		if at < 0 {
			root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: name}, off)
		} else {
			root.Content[at] = off
		}
	}
	kept := false
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value != "workflows" {
			continue
		}
		for _, w := range root.Content[i+1].Content {
			var named struct{ Name string }
			if w.Decode(&named) == nil && "workflow "+named.Name == blocks["feature-failures-are-hidden"] {
				root.Content[i+1].Content = []*yaml.Node{w}
				kept = true
				break
			}
		}
	}
	if !kept {
		return fmt.Errorf("%s has no %s, which has to catch a planted bug", path, blocks["feature-failures-are-hidden"])
	}
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return err
	}
	return os.WriteFile(path, out.Bytes(), 0o644)
}

// The three things an engine can say about one item.
const (
	passed   = "passed"
	failed   = "failed"
	couldNot = "could not check"
)

// admits are the findings that say the engine could not look, by exact name. The
// list only chooses words: one that is missing here counts as a failure, and an
// engine that stops raising it disagrees all the same.
var admits = map[string]bool{
	"ui.unverified":               true,
	"workflows_unverified":        true,
	"unevaluated":                 true,
	"egress_evidence_unverified":  true,
	"chaos.invariant.unevaluated": true,
}

// answer is what one run says about one item.
type answer struct {
	state string
	// count is how many findings share the item, and 1 for anything else.
	count int
}

// weaker says whether now is a weaker answer than was. Only a check that turned
// into a stop, or the same answer, is not.
func weaker(was, now answer) bool {
	if was.state == now.state {
		return now.count < was.count
	}
	return now.state != failed
}

// run is one run of one engine.
type run struct {
	exit     int
	commit   string
	markdown string
	log      string
	// reason is why the run stopped, when the report says so.
	reason string
	// finished is false for a run that wrote no report, or one whose
	// environment never came up.
	finished bool
	items    map[string]answer
	// stops are the entries of the report that stop the change, by kind and name,
	// each with what it says.
	stops map[string]string
}

// at is what the run says about an item it may not mention. No finding means
// the check passed. A workflow, a check or an invariant that is gone was not
// looked at.
func (r run) at(item string) answer {
	if a, ok := r.items[item]; ok {
		return a
	}
	if strings.HasPrefix(item, "finding ") {
		return answer{state: passed}
	}
	return answer{state: couldNot, count: 1}
}

// missed names the planted bugs that did not stop this run. What the report's
// text says is not enough: an engine that turned a stop into a warning still
// writes about it, and a name can stand in a note or a title. The entry itself has
// to stop the change, and then be worded as written.
func (r run) missed(plants []plant, words func(plant) *regexp.Regexp) []string {
	var out []string
	for _, p := range plants {
		says, stopped := r.stops[p.blocks]
		worded := words(p).MatchString(r.markdown)
		if strings.HasPrefix(p.blocks, "check ") {
			worded = worded && words(p).MatchString(says)
		}
		if !stopped || !worded {
			out = append(out, p.name)
		}
	}
	return out
}

// blocks is the entry of the report that each planted bug has to stop the change
// as: a workflow or a check whose verdict is fail, or a finding at the level fail.
var blocks = map[string]string{
	"feature-failures-are-hidden": "workflow read-why-a-run-failed",
	"access-viewer-changes-roles": "check a-viewer-is-refused-by-the-api",
	"migration-opens-tenants":     "finding security.authz.cross_tenant",
}

type plant struct {
	name   string
	blocks string
	// The reason in the base's words and in the release's, because main may have
	// reworded a finding since the release.
	reason, inRelease *regexp.Regexp
}

func inBase(p plant) *regexp.Regexp    { return p.reason }
func inRelease(p plant) *regexp.Regexp { return p.inRelease }

type input struct {
	release, change []run
	plants          []plant
	settled         map[string]string
	// unused are settled lines that do nothing, with why.
	unused []string
	// newer is what the release said about main's manifest when it was too new
	// for it, and both engines ran with the release's own.
	newer string
}

type verdict struct {
	code  int
	title string
	why   []string
	notes []string
}

func compare(in input) verdict {
	v := verdict{notes: append([]string(nil), in.unused...)}
	if in.newer != "" {
		v.notes = append(v.notes, "The release does not know something main's `antifailure.yaml` uses, "+
			"so BOTH ENGINES RAN WITH THE RELEASE'S OWN MANIFEST. What is new in main's was not compared. The release said:\n\n"+
			quote(in.newer))
	}

	var ours []run
	for i, r := range in.change {
		if r.exit == 0 {
			return v.red("Disagree", fmt.Sprintf("Main's engine passed code with %s planted in it (run %d). It exited 0. "+
				"This cannot be settled.", count(len(in.plants), "bug"), i+1))
		}
		if r.finished {
			ours = append(ours, r)
		}
	}
	missedBy := map[string]int{}
	for _, r := range ours {
		for _, name := range r.missed(in.plants, inBase) {
			missedBy[name]++
		}
	}
	var missed []string
	for _, name := range keys(missedBy) {
		if missedBy[name] == len(ours) {
			missed = append(missed, fmt.Sprintf("Main's engine did not catch the planted bug `%s` for its written reason. "+
				"This cannot be settled.", name))
		} else {
			v.notes = append(v.notes, fmt.Sprintf("Main's engine caught `%s` in %d of %d runs.", name, len(ours)-missedBy[name], len(ours)))
		}
	}
	if len(missed) > 0 {
		return v.red("Disagree", missed...)
	}

	// The release has to have caught every planted bug, each for its written
	// reason. One that could not sign in, say, stops for that, and two engines
	// that stop for the wrong thing have not agreed about anything.
	var theirs []run
	missedBy = map[string]int{}
	finished := 0
	for _, r := range in.release {
		if !r.finished {
			continue
		}
		finished++
		names := r.missed(in.plants, inRelease)
		for _, name := range names {
			missedBy["`"+name+"`"]++
		}
		if len(names) == 0 && r.exit != 0 {
			theirs = append(theirs, r)
		}
	}
	if len(theirs) < enough {
		switch {
		case len(missedBy) > 0:
			return v.broken("The release did not catch " + strings.Join(keys(missedBy), ", ") +
				" for the written reason in enough of its runs." + tail(in.release))
		case finished < enough:
			return v.broken("The release did not finish enough runs." + tail(in.release))
		}
		return v.broken("The release passed code with bugs planted in it.")
	}
	if len(ours) < enough {
		return v.red("Disagree", "The release finished its runs and main's engine did not."+tail(in.change))
	}

	// A difference counts when every run of the release is ahead of every run of
	// main's engine. Anything else is something one engine does not say every time.
	items := map[string]bool{}
	for _, r := range append(append([]run(nil), theirs...), ours...) {
		for item := range r.items {
			items[item] = true
		}
	}
	var open []string
	for _, item := range keys(items) {
		ahead, behind, pairs := 0, 0, 0
		var was, now answer
		for _, t := range theirs {
			for _, o := range ours {
				pairs++
				_, known := t.items[item]
				if !known && !strings.HasPrefix(item, "finding ") {
					continue // the release was never asked
				}
				was, now = t.at(item), o.at(item)
				if weaker(was, now) {
					ahead++
				} else if weaker(now, was) {
					behind++
				}
			}
		}
		reason, settled := in.settled[item]
		switch {
		case ahead == pairs && settled:
			v.notes = append(v.notes, fmt.Sprintf("Settled: `%s`. %s", item, clean(reason)))
		case ahead == pairs:
			open = append(open, fmt.Sprintf("`%s`: the release %s, main's engine %s.", item, was.words(), now.words()))
		case ahead > 0:
			v.notes = append(v.notes, fmt.Sprintf("Not the same in every run, so not counted: `%s`.", item))
		case behind == pairs && now.state == failed:
			v.notes = append(v.notes, fmt.Sprintf("Only main's engine stops for `%s`, or for more of it.", item))
		case was.state == couldNot && now.state == couldNot:
			v.notes = append(v.notes, fmt.Sprintf("Neither engine could check `%s`.", item))
		}
	}
	if len(open) > 0 {
		return v.red("Disagree", append(open,
			"If main's engine is right, add a line to `tools/lastrelease/settled.txt` for each item: the item, ` | `, and why the release is wrong.")...)
	}
	v.code, v.title = exitGood, "Agree"
	v.why = []string{fmt.Sprintf("Both engines caught %s for the written reasons, and main's is no weaker anywhere else.",
		count(len(in.plants), "planted bug"))}
	return v
}

func (a answer) words() string {
	switch {
	case a.state == couldNot:
		return "said it could not check"
	case a.state == failed && a.count > 1:
		return fmt.Sprintf("stops for %d of them", a.count)
	case a.state == failed:
		return "stops"
	}
	return "lets it pass"
}

func (v verdict) red(title string, why ...string) verdict {
	v.code, v.title, v.why = exitDisagree, title, why
	return v
}

func (v verdict) broken(why ...string) verdict {
	v.code, v.title, v.why = exitBroken, "Broken: nothing was judged", why
	return v
}

func (v verdict) markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "## %s\n", v.title)
	for _, w := range v.why {
		fmt.Fprintf(&b, "\n%s\n", w)
	}
	if len(v.notes) > 0 {
		b.WriteString("\n### Notes\n\n")
		for _, n := range v.notes {
			fmt.Fprintf(&b, "* %s\n", n)
		}
	}
	return b.String()
}

type paths struct {
	release, change, head             string
	plants, reasons, reasonsInRelease string
	settled, settledInRelease         string
}

func read(from paths) (input, error) {
	var in input
	var err error
	if in.settled, in.unused, err = readSettled(from.settled, from.settledInRelease); err != nil {
		return in, err
	}
	if in.plants, err = readPlants(from.plants, from.reasons, from.reasonsInRelease); err != nil {
		return in, err
	}
	if in.release, err = readRuns(from.release); err != nil {
		return in, err
	}
	if in.change, err = readRuns(from.change); err != nil {
		return in, err
	}
	said, err := readFile(filepath.Join(from.release, "newer.json"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return in, err
	}
	in.newer = string(said)
	return in, nil
}

// readRuns reads the folders run-1, run-2 and so on.
func readRuns(dir string) ([]run, error) {
	var runs []run
	for n := 1; ; n++ {
		at := filepath.Join(dir, fmt.Sprintf("run-%d", n))
		if _, err := os.Lstat(at); errors.Is(err, fs.ErrNotExist) {
			return runs, nil
		}
		r, err := readRun(at)
		if err != nil {
			return nil, err
		}
		runs = append(runs, r)
	}
}

// readFile reads an ordinary file of a sane size, because other machines wrote
// what this reads.
func readFile(path string) ([]byte, error) {
	at, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !at.Mode().IsRegular() || at.Size() > maxFile {
		return nil, fmt.Errorf("%s is not an ordinary file of at most %d bytes", path, maxFile)
	}
	return os.ReadFile(path)
}

// unknownKey is one line of af's list of problems, for a key it does not know.
var unknownKey = regexp.MustCompile(`^(line \d+(, column \d+)?: )?Unknown key "[^"]+"\.`)

// refusedAsNewer says whether an engine refused a manifest only because the
// manifest is newer than the engine. af has one code for a newer schema version
// and none for an unknown key, which comes under the code for any invalid
// manifest, so every problem it lists has to be an unknown key.
func refusedAsNewer(explain []byte) bool {
	var said struct{ Code, Message string }
	if json.Unmarshal(explain, &said) != nil {
		return false
	}
	switch said.Code {
	case "AF-MAN-003":
		return true
	case "AF-MAN-002":
	default:
		return false
	}
	_, detail, ok := strings.Cut(said.Message, " is not valid: ")
	if !ok {
		return false
	}
	problems := strings.Split(strings.TrimSpace(detail), "\n")
	if len(problems) > 1 {
		if !strings.HasSuffix(problems[0], " problems.") {
			return false
		}
		problems = problems[1:]
	}
	for _, p := range problems {
		if !unknownKey.MatchString(strings.TrimSpace(p)) {
			return false
		}
	}
	return true
}

// position is a number the engine gives a page or a response in the order it
// saw them. It changes from run to run, so findings that differ only in it
// share an item and are counted.
var position = regexp.MustCompile(`#\d+`)

// report is the part of af ci's JSON report this reads. An element that cannot
// be read ends the comparison and names itself: the two engines are different
// versions, and a list quietly read as shorter than it is would look like an
// engine that stopped looking.
type report struct {
	Commit     string
	Declared   int
	Skipped    string
	Stopped    string
	Workflows  []json.RawMessage
	Invariants []json.RawMessage
	Checks     []json.RawMessage
	Findings   []json.RawMessage
}

func readRun(dir string) (run, error) {
	r := run{items: map[string]answer{}, stops: map[string]string{}}
	body, err := readFile(filepath.Join(dir, "exit"))
	if err != nil {
		return r, err
	}
	if r.exit, err = strconv.Atoi(strings.TrimSpace(string(body))); err != nil {
		return r, fmt.Errorf("%s does not hold an exit code", filepath.Join(dir, "exit"))
	}
	if body, err := readFile(filepath.Join(dir, "log")); err == nil {
		r.log = string(body)
	}
	if body, err := readFile(filepath.Join(dir, "report.md")); err == nil {
		r.markdown = string(body)
	}
	body, err = readFile(filepath.Join(dir, "report.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	var rep report
	if err := json.Unmarshal(body, &rep); err != nil {
		return r, fmt.Errorf("%s: %w", filepath.Join(dir, "report.json"), err)
	}
	r.commit = rep.Commit
	r.reason = strings.TrimSpace(rep.Skipped + "\n" + rep.Stopped)
	r.finished = rep.Skipped == "" && (rep.Declared == 0 || len(rep.Workflows) > 0)
	unreadable := func(kind string, i int, err error) error {
		if err == nil {
			err = errors.New("it has no name")
		}
		return fmt.Errorf("%s: %s %d could not be read: %w", filepath.Join(dir, "report.json"), kind, i+1, err)
	}
	for _, list := range []struct {
		kind string
		of   []json.RawMessage
	}{{"workflow", rep.Workflows}, {"check", rep.Checks}} {
		for i, raw := range list.of {
			var w struct{ Name, Verdict, Detail string }
			if err := json.Unmarshal(raw, &w); err != nil || w.Name == "" {
				return r, unreadable(list.kind, i, err)
			}
			r.items[clean(list.kind+" "+w.Name)] = answer{said(w.Verdict), 1}
			if w.Verdict == "fail" {
				r.stops[list.kind+" "+w.Name] = w.Detail
			}
		}
	}
	for i, raw := range rep.Invariants {
		var v struct {
			Name, Error string
			Held        bool
		}
		if err := json.Unmarshal(raw, &v); err != nil || v.Name == "" {
			return r, unreadable("invariant", i, err)
		}
		a := answer{failed, 1}
		if v.Error != "" {
			a.state = couldNot
		} else if v.Held {
			a.state = passed
		}
		r.items[clean("invariant "+v.Name)] = a
	}
	for i, raw := range rep.Findings {
		var f struct{ Rule, Level, Where string }
		if err := json.Unmarshal(raw, &f); err != nil || f.Rule == "" {
			return r, unreadable("finding", i, err)
		}
		// Only a finding that stops the change is an answer. A warning lets it
		// through, so a stop that became one is a weaker engine.
		if f.Level != "fail" {
			continue
		}
		r.stops["finding "+f.Rule] += f.Where + ", "
		where := position.ReplaceAllString(f.Where, "#")
		// The inspection of the interface walks as far as its time allows, so the
		// page it finds a defect on changes from run to run of one engine. The
		// kind of defect and how many there are can be compared.
		if strings.HasPrefix(f.Rule, "ui.") {
			where = ""
		}
		item := clean("finding " + f.Rule + " " + where)
		a := answer{failed, r.items[item].count + 1}
		if admits[f.Rule] {
			a.state = couldNot
		}
		r.items[item] = a
	}
	// A failed check stops the change through a finding, whose level the policy
	// decides.
	for name := range r.stops {
		if check, ok := strings.CutPrefix(name, "check "); ok && !strings.Contains(", "+r.stops["finding check_failed"], ", "+check+", ") {
			delete(r.stops, name)
		}
	}
	return r, nil
}

// said reads a verdict word. A word this does not know is no answer, which is
// the rule the engine's own report follows.
func said(verdict string) string {
	switch verdict {
	case "fail":
		return failed
	case "pass", "flaky", "warn":
		return passed
	}
	return couldNot
}

func readPlants(names, reasons, inRelease string) ([]plant, error) {
	ours, err := readReasons(reasons)
	if err != nil {
		return nil, err
	}
	theirs, err := readReasons(inRelease)
	if err != nil {
		return nil, err
	}
	var out []plant
	for _, name := range strings.Split(names, ",") {
		p := plant{name, blocks[name], ours[name], theirs[name]}
		if p.reason == nil {
			return nil, fmt.Errorf("%s does not say how the planted bug %q is caught", reasons, name)
		}
		if p.blocks == "" {
			return nil, fmt.Errorf("nothing says which entry of a report the planted bug %q has to stop the change as", name)
		}
		if p.inRelease == nil {
			p.inRelease = p.reason
		}
		out = append(out, p)
	}
	return out, nil
}

func readReasons(path string) (map[string]*regexp.Regexp, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	out := map[string]*regexp.Regexp{}
	for _, line := range strings.Split(string(body), "\n") {
		name, reason, _ := strings.Cut(line, " ")
		if reason = strings.TrimSpace(reason); reason == "" {
			continue
		}
		if out[name], err = regexp.Compile("(?m)" + reason); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	return out, nil
}

// readSettled reads the lines a person wrote to settle a disagreement.
//
// A LINE ENDS BY ITSELF. A line the release already has is not used: that
// release was built with the change the line was written for, so the two
// engines agree again and the line could only hide something new.
func readSettled(path, release string) (map[string]string, []string, error) {
	lines := map[string][]string{}
	for _, p := range []string{path, release} {
		body, err := readFile(p)
		if err != nil {
			return nil, nil, err
		}
		for _, line := range strings.Split(string(body), "\n") {
			if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
				lines[p] = append(lines[p], line)
			}
		}
	}
	old := map[string]bool{}
	for _, line := range lines[release] {
		old[line] = true
	}
	settled := map[string]string{}
	var unused []string
	for _, line := range lines[path] {
		item, reason, _ := strings.Cut(line, " | ")
		item, reason = clean(item), strings.TrimSpace(reason)
		switch {
		case old[line]:
			unused = append(unused, fmt.Sprintf("The release already has this settled line, so it is not used and can be deleted: `%s`.", item))
		case reason == "":
			unused = append(unused, fmt.Sprintf("This settled line gives no reason, so it is not used: `%s`.", item))
		default:
			settled[item] = reason
		}
	}
	return settled, unused, nil
}

// clean makes one line of plain text of something another machine wrote, so it
// can stand in the summary between backquotes.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '`':
			return '\''
		case unicode.IsControl(r):
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

func quote(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '`':
			return '\''
		case unicode.IsControl(r) && r != '\n':
			return ' '
		}
		return r
	}, s)
	return "```text\n" + strings.TrimSpace(s) + "\n```"
}

// timings is the table of where the time went, which af prints after each command
// and which is not why one stopped.
var timings = regexp.MustCompile(`(?m)^ *Where the time went *\n(?: +\S+.*\d\.\d.*\n?)*`)

func tail(runs []run) string {
	if len(runs) == 0 {
		return " It never ran."
	}
	r := runs[len(runs)-1]
	if r.reason != "" {
		return fmt.Sprintf(" Its last run exited %d and gave this reason:\n\n%s", r.exit, quote(r.reason))
	}
	lines := strings.Split(strings.TrimSpace(timings.ReplaceAllString(r.log, "")), "\n")
	if len(lines) > 15 {
		lines = lines[len(lines)-15:]
	}
	return fmt.Sprintf(" Its last run exited %d. The end of its output:\n\n%s", r.exit, quote(strings.Join(lines, "\n")))
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func count(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %ss", n, one)
}
