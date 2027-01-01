// Command gatecheck proves that `just gate` runs what CI runs.
//
// CONTRIBUTING.md makes a specific promise: "That runs every quality gate the
// CI runs, in the same order, with the same tool versions. If it is green
// locally it is green in CI." That promise is worth having and it rots without
// anything watching it. Somebody adds a job to the workflow, the justfile does
// not learn about it, and from then on a green local run means less than the
// document says it does. Nobody finds out until a pull request that passed
// locally fails in CI, which is exactly the moment the promise was supposed to
// prevent.
//
// So this compares the two. It is deliberately not a full YAML or justfile
// parser: it looks for the commands that constitute a gate, on both sides, and
// reports anything CI runs that `just gate` does not. Being approximate is
// fine; being silent is not.
//
// A gate is a command AND the directory it runs in. Keyed on the command
// alone, `go test ./...` in engine and the same in tools are one gate, and
// covering either covered both; so are `npm test` in web and in ee/web, and
// `npm run build` in www, docs and console. The directory is in neither
// command: CI carries it in `working-directory:` or a `cd` inside a `run:`
// block, and the justfile in `cd`, `--prefix` or `-C`. Reading it means
// reading each side in blocks rather than in lines, which is what blocks.go
// and scan.go do.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// A gate is a command worth failing over. Matching on these rather than on
// every line keeps `cd`, `echo`, and shell plumbing out of the comparison,
// which would otherwise make this noisy enough that somebody deletes it.
//
// `cmd` anchors each one at a word boundary so that a substring of a longer
// token is not a match, and quoted spans are removed before matching. Both are
// there for one observed failure: `echo "go test is not being run here"`
// registered as a gate called `gotest is`, which is how a check starts
// reporting drift that does not exist and gets deleted for being noisy.
const cmd = "(?:^|[\\s;&|(])"

// `npm run <script>` is a gate family, every script of it, with no rule shaped
// around the one exception. Without this pattern `npm run build` in www, in
// docs and in console matched nothing at all, which is worse than matching
// coarsely: it is not one gate seen three times, it is three gates seen never.
// It is also how `npm run check:seo` sat in ci.yml on every pull request, with
// 32 assertions about the shipped marketing site, and nothing in the justfile
// running it. A script that should not be in `just gate` is exempt by name
// with its reason, the same as every other exemption here, because the next
// `npm run` somebody adds to CI must be reported rather than skipped by a rule
// written for `seed`.
//
// The npm class carries `"` and `$` because a quoted span is replaced with `""`
// rather than dropped, and an argument can be a shell variable. Without them
// `npx --prefix "$root" tsc` reads as no gate at all, and `just typecheck`
// became invisible here the day it started deriving its projects from the tree
// instead of naming them. A gate this cannot see is a gate it silently stops
// pairing, which is the failure this tool exists to prevent.
//
// `\.{1,2}/tools/` because ci.yml spells one of them `cd engine && go run
// ../tools/scanrepo ..`. Against `\./tools/` that line matched nothing at all,
// so the only credential scan this repository runs was invisible to the tool
// whose job is to notice a gate on one side and not the other. A gate this
// cannot see is a gate it silently stops pairing.
var gatePatterns = []*regexp.Regexp{
	regexp.MustCompile(cmd + `go run \.{1,2}/tools/(\w+)`),
	regexp.MustCompile(cmd + `go (test|vet|build) ([^\s|;&]+)`),
	regexp.MustCompile(cmd + `(npm|npx) [\w\s./"$-]*?(test|tsc)\b`),
	regexp.MustCompile(cmd + `(npm|npx) [\w\s./"$-]*?run ([\w:.-]+)`),
	regexp.MustCompile(cmd + `gofmt -l`),
	regexp.MustCompile(cmd + `node --test`),
}

// quoted spans, removed before matching so that a command named inside a
// message is not mistaken for a command being run.
var quoted = regexp.MustCompile(`"[^"]*"|'[^']*'`)

// gate is one thing that must happen on both sides.
//
// dir is part of the identity because the directory is what tells two
// otherwise identical gates apart, and it is in neither command: CI carries it
// in `working-directory:` and the justfile in `cd` or `--prefix`. Without it
// `go test ./...` in engine and `go test ./...` in tools are one gate, and
// covering either covers both.
//
// The exception is `go run ./tools/X`, which carries no directory. Those tools
// take the tree to scan as an argument, so `cd engine && go run ../tools/scanrepo ..`
// and `go run ./tools/scanrepo .` scan the same thing from different places.
// Keying them on the directory would report drift that is not drift, which is
// how a check starts being ignored.
type gate struct {
	kind string // "tool", "gotest", "govet", "gobuild", "npm", "gofmt", "nodetest"
	arg  string
	dir  string // where it runs; empty for kinds the directory does not identify
}

func (g gate) String() string {
	s := g.kind
	if g.arg != "" {
		s += " " + g.arg
	}
	if g.dir != "" {
		s += " in " + g.dir
	}
	return s
}

// same reports whether two gates are the same command, ignoring where it ran.
func (g gate) same(other gate) bool {
	return g.kind == other.kind && g.arg == other.arg
}

func main() {
	root := flag.String("root", ".", "repository root")
	flag.Parse()
	if args := flag.Args(); len(args) > 0 {
		*root = args[0]
	}

	justPath := filepath.Join(*root, "justfile")

	// Every workflow that runs on a pull request, not just ci.yml, plus the
	// workflows listed in readWithoutPullRequestTrigger. The promise being kept
	// is "a green `just gate` means a green CI", and that promise is about
	// whatever runs against a contributor's branch. Reading one file by
	// name would mean a second workflow could carry gates the justfile has
	// never heard of, and nothing would say so.
	//
	// Workflows that do not run on pull requests are out of scope by the same
	// reasoning rather than by an exception: publish.yml runs once a commit is
	// on main and CI has passed on it, long after the gate had its say.
	workflows, err := pullRequestWorkflows(filepath.Join(*root, ".github", "workflows"))
	if err != nil {
		fail("reading workflows: %v", err)
	}
	if len(workflows.paths) == 0 {
		fail("found no workflow that runs on pull requests. Either they stopped " +
			"running on pull requests, or this check has stopped recognising them.")
	}

	just, err := os.ReadFile(justPath)
	if err != nil {
		fail("reading %s: %v\n\nCONTRIBUTING.md promises `just gate`. Without a "+
			"justfile that promise is a lie in the first document a contributor reads.", justPath, err)
	}

	ciPath := strings.Join(workflows.names(), ", ")

	// A workflow this stops reading is worse than one it never read: the gates
	// go quiet and the count still looks healthy because five other files
	// carry it. Nothing said so while the comparison was line based, because
	// there was no structure to lose. There is now, so a file that has `run:`
	// steps and yields none of them is a parse failure and says which file.
	for i, source := range workflows.sources {
		if hasRunStep(source) && len(workflowBlocks(workflows.paths[i], source)) == 0 {
			fail("read no steps out of %s, which has `run:` steps in it. This check "+
				"has stopped recognising the shape of that workflow, and every gate "+
				"in it is now invisible rather than reported.", workflows.paths[i])
		}
	}

	ciGates := scan(workflows.blocks())

	recipes := justRecipes(string(just))
	if dups := duplicateRecipes(recipes); len(dups) > 0 {
		fail("%s defines a recipe name more than once:\n  %s\n\njust refuses the whole "+
			"file on a redefinition, so every recipe in it stops, `just gate` and `just merge` "+
			"included, and so does every CI step that calls just. Rename one of them.",
			justPath, strings.Join(dups, "\n  "))
	}
	reachable := reachableFromGate(recipes)
	justGates := scan(recipeBlocks(recipes))

	if len(ciGates) == 0 {
		fail("found no gates in %s. Either the workflow stopped running any, or "+
			"this check has stopped recognising them. Both are worth stopping for.", ciPath)
	}
	if len(justGates) == 0 {
		fail("found no gates in %s, which cannot be right if `just gate` exists.", justPath)
	}

	var missing []gap
	var stale []string
	var loose []string
	usedExemption := map[string]bool{}
	for _, key := range sortedEntries(ciGates) {
		// Exemption first. Whether the justfile happens to carry a recipe for
		// an exempt gate is beside the point: the exemption records that `gate`
		// does not run it, and `just vuln` existing is what makes that bearable
		// rather than what makes the exemption unnecessary. Checking justGates
		// first would leave the exemption looking unused and report it stale.
		if _, ok := exemptFromGate[key]; ok {
			usedExemption[key] = true
			continue
		}
		switch how, where := pairedWith(ciGates[key].gate, justGates, reachable); how {
		case pairedExactly:
			// Nothing to say. This is the ordinary case.
		case pairedByRuntimeDir:
			loose = append(loose, key+"  <-  justfile: "+where+
				"\n        (the justfile works its directory out at run time, so the directory was not compared)")
		case pairedByWholeModule:
			loose = append(loose, key+"  <-  justfile: "+where+
				"\n        (the wider target runs this package, so the pattern was not compared)")
		default:
			missing = append(missing, gapFor(ciGates[key].gate, key, justGates, reachable))
		}
	}
	// An exemption that no longer matches anything is dead code in a policy: it
	// reads as a considered decision about a gate that is not there any more,
	// and it would silently cover a future gate that happened to take the same
	// name.
	for _, g := range sortedExemptions() {
		if !usedExemption[g] {
			stale = append(stale, g)
		}
	}

	// The same comparison the other way round, which is the direction the
	// failure that earned it lived in.
	//
	// `just _generated` ran `cp schemas/manifest.v1.json
	// engine/internal/manifest/manifest.v1.json` and ci.yml did not, so the
	// embedded schema could only ever be compared by somebody running the
	// gate on a laptop. It sat stale on main for thirteen commits. Both sides
	// reported under the words "generated files are current", and this tool,
	// which exists precisely to fail the build when the local recipe and the
	// CI gate disagree, could not see it: every comparison here started from a
	// CI gate and asked whether the justfile covered it, so a gate the
	// justfile ran and no workflow ran was not a question anybody asked.
	//
	// It is worth failing over for the reason the forward direction is worth
	// failing over, pointed the other way. CI is the mandatory run; `just
	// gate` is the one a contributor may or may not remember. A gate only the
	// justfile runs does not block a pull request, so the property it guards
	// is guarded by habit. Three of them were in that state when this was
	// written, and one of them had already let a stale file onto main.
	var unenforced []gap
	var looseReverse []string
	usedCIExemption := map[string]bool{}
	for _, key := range sortedEntries(justGates) {
		e := justGates[key]
		if !anyReachable(e.blocks, reachable) {
			continue
		}
		if _, ok := exemptFromCI[key]; ok {
			usedCIExemption[key] = true
			continue
		}
		switch how, where := pairedWith(e.gate, ciGates, nil); how {
		case pairedExactly:
			// Nothing to say. This is the ordinary case.
		case pairedByRuntimeDir:
			looseReverse = append(looseReverse, key+"  ->  workflow: "+where+
				"\n        (a directory worked out at run time, so the directory was not compared)")
		case pairedByWholeModule:
			looseReverse = append(looseReverse, key+"  ->  workflow: "+where+
				"\n        (the wider target runs this package, so the pattern was not compared)")
		default:
			unenforced = append(unenforced, gap{
				ci:     key + " in " + strings.Join(e.blocks, ", "),
				reason: reverseReason(e.gate, ciGates),
			})
		}
	}
	// An exemption in the other map goes stale the same way and for the same
	// reason: it reads as a considered decision about a gate `just gate` no
	// longer runs, and it would silently cover the next gate to take the name.
	var staleCI []string
	for _, g := range sortedCIExemptions() {
		if !usedCIExemption[g] {
			staleCI = append(staleCI, g)
		}
	}

	// The `gate` recipe has to actually invoke the individual recipes, or the
	// justfile could define every gate and run none of them.
	uncalled := uncalledByGate(recipes, reachable)

	// The fast lane has to be a subset of the full lane. A recipe `gate` runs
	// that `gate-full` does not reach would block every push and then never be
	// run by the nightly lane, so the two lanes would disagree about what a
	// green run means.
	fastOutside := fastLaneOutsideFull(recipes, reachable)

	if len(missing) == 0 && len(unenforced) == 0 && len(uncalled) == 0 &&
		len(fastOutside) == 0 && len(stale) == 0 && len(staleCI) == 0 {
		report(len(workflows.paths), ciGates, len(usedExemption), loose,
			len(justGates), len(usedCIExemption), looseReverse)
		return
	}

	if len(missing) > 0 {
		fmt.Fprintf(os.Stderr, "gatecheck: CI runs %d %s `just gate-full` does not:\n",
			len(missing), plural(len(missing), "thing", "things"))
		for _, m := range missing {
			fmt.Fprintf(os.Stderr, "  %s\n", m.ci)
			fmt.Fprintf(os.Stderr, "      %s\n", m.reason)
		}
		fmt.Fprintf(os.Stderr, "\nA gate is the command AND the directory it runs in: `go test ./...`\n"+
			"in engine and in tools are two gates, and so is `npm test` in web and in\n"+
			"ee/web. Add a recipe that runs it where CI runs it, and call it from `gate-full`.\n")
	}
	if len(unenforced) > 0 {
		fmt.Fprintf(os.Stderr, "\ngatecheck: `just gate-full` runs %d %s no pull request workflow runs:\n",
			len(unenforced), plural(len(unenforced), "gate", "gates"))
		for _, u := range unenforced {
			fmt.Fprintf(os.Stderr, "  %s\n", u.ci)
			fmt.Fprintf(os.Stderr, "      %s\n", u.reason)
		}
		fmt.Fprintf(os.Stderr, "\nA gate only the justfile runs does not block a pull request. Add it to a\n"+
			"workflow that runs on one, or add it to exemptFromCI with the reason it\n"+
			"cannot run there. `cp schemas/manifest.v1.json engine/...` was in exactly\n"+
			"this state and let a stale file sit on main for thirteen commits.\n")
	}
	if len(stale) > 0 {
		fmt.Fprintf(os.Stderr, "\ngatecheck: these gates are exempt from `just gate-full` but no workflow runs them:\n")
		for _, g := range stale {
			fmt.Fprintf(os.Stderr, "  %s\n", g)
		}
		fmt.Fprintf(os.Stderr, "\nRemove the exemption. A reason to skip a gate that is gone "+
			"describes nothing, and it would quietly cover the next gate to take that name.\n")
	}
	if len(staleCI) > 0 {
		fmt.Fprintf(os.Stderr, "\ngatecheck: these gates are exempt from CI but `just gate-full` does not run them:\n")
		for _, g := range staleCI {
			fmt.Fprintf(os.Stderr, "  %s\n", g)
		}
		fmt.Fprintf(os.Stderr, "\nRemove the exemption. A reason why a gate cannot run in CI describes "+
			"nothing\nonce nothing runs it locally either.\n")
	}
	if len(fastOutside) > 0 {
		fmt.Fprintf(os.Stderr, "\ngatecheck: the fast lane (`just gate`) runs %d %s the full lane (`just gate-full`) does not:\n",
			len(fastOutside), plural(len(fastOutside), "recipe", "recipes"))
		for _, f := range fastOutside {
			fmt.Fprintf(os.Stderr, "  %s\n", f)
		}
		fmt.Fprintf(os.Stderr, "\nThe fast lane is a subset of the full lane. A recipe `gate` calls must also be\n"+
			"reached from `gate-full`, or a push is blocked by something the nightly run never checks.\n")
	}
	if len(uncalled) > 0 {
		fmt.Fprintf(os.Stderr, "\ngatecheck: these recipes exist and `just gate-full` never calls them:\n")
		for _, u := range uncalled {
			fmt.Fprintf(os.Stderr, "  %s\n", u)
		}
		fmt.Fprintf(os.Stderr, "\nA gate the one command does not run is a gate nobody runs.\n")
	}
	fmt.Fprintf(os.Stderr, "\nCONTRIBUTING.md says `just gate-full` runs every gate CI runs. "+
		"That is only true while these agree.\n")
	os.Exit(1)
}

// duplicateRecipes names every recipe name that heads more than one recipe,
// with the line of each header, in the order the names first appear.
//
// just refuses the whole justfile when a name is defined twice, so one repeated
// name stops every recipe in the file. Nothing else in this check could see it:
// recipes are read into a slice, both copies were parsed, and a CI command that
// matched either of them paired cleanly. #409 added a second `runbookcheck` 250
// lines after the one #213 added, git merged it without a conflict, this check
// passed, and the conformance job died on `just k8s-conformance` because just
// would not read the file at all.
func duplicateRecipes(recipes []recipe) []string {
	lines := map[string][]int{}
	var order []string
	for _, r := range recipes {
		if r.assigns {
			continue
		}
		if _, seen := lines[r.name]; !seen {
			order = append(order, r.name)
		}
		lines[r.name] = append(lines[r.name], r.line)
	}
	var out []string
	for _, name := range order {
		at := lines[name]
		if len(at) < 2 {
			continue
		}
		nums := make([]string, len(at))
		for i, n := range at {
			nums[i] = fmt.Sprint(n)
		}
		listed := strings.Join(nums[:len(nums)-1], ", ") + " and " + nums[len(nums)-1]
		out = append(out, fmt.Sprintf("`%s` heads %d recipes, on lines %s", name, len(at), listed))
	}
	return out
}

// runStep matches a step's `run:` key, which is the only thing in a workflow
// that carries a gate.
var runStep = regexp.MustCompile(`(?m)^\s+-?\s*run:`)

func hasRunStep(source string) bool { return runStep.MatchString(source) }

// report says what was checked, in the terms it was checked in.
//
// The sentence this replaced said "every one reachable from `just gate`" and
// checked two weaker things: that the command appeared somewhere in the
// justfile, and, separately, that every gate-shaped recipe was called. A
// command sitting in a recipe `gate` never runs satisfied the first and was
// never held to the second, so the line claimed a property it did not test.
// This one names the number of workflows read, the fact that the directory is
// part of the pairing, the gates that are exempt rather than paired, and the
// gates whose directory or whose package pattern could not be compared, and
// the same three numbers for the reverse direction. A reader should not be
// able to come away believing anything stronger than what ran.
func report(workflows int, ciGates map[string]*entry, exempt int, loose []string,
	justGates, ciExempt int, looseReverse []string) {
	fmt.Printf("gatecheck: %d gates in %d pull request workflows.\n", len(ciGates), workflows)
	fmt.Printf("  %d paired by command and directory to a recipe `just gate-full` reaches.\n",
		len(ciGates)-exempt-len(loose))
	if len(loose) > 0 {
		fmt.Printf("  %d paired more weakly than by command AND directory, and each says\n"+
			"    which part of it was not compared:\n", len(loose))
		for _, l := range loose {
			fmt.Printf("      %s\n", l)
		}
	}
	fmt.Printf("  %d exempt by name in exemptFromGate, with the reason recorded there.\n", exempt)
	fmt.Printf("And the other way: %d gates in the justfile, of which the ones `just gate-full`\n"+
		"  reaches all run in a pull request workflow, bar %d exempt by name in\n"+
		"  exemptFromCI. That direction is separate because a gate only the justfile\n"+
		"  runs does not block a pull request.\n", justGates, ciExempt)
	if len(looseReverse) > 0 {
		fmt.Printf("  %d of those paired more weakly than by command AND directory:\n", len(looseReverse))
		for _, l := range looseReverse {
			fmt.Printf("      %s\n", l)
		}
	}
}

// reverseReason says HOW a justfile gate is not covered by CI, in the same
// three shapes the forward direction uses, so that a failure names the thing to
// go and look at rather than only the thing that is missing.
func reverseReason(g gate, ciGates map[string]*entry) string {
	var elsewhere []string
	for _, k := range sortedEntries(ciGates) {
		if ciGates[k].gate.same(g) {
			elsewhere = append(elsewhere, k)
		}
	}
	if len(elsewhere) > 0 {
		return "the workflows run this only in " + strings.Join(elsewhere, ", ")
	}
	return "no workflow that runs on a pull request runs this"
}

// pairing is how a CI gate was matched on the justfile side.
type pairing int

const (
	notPaired pairing = iota
	pairedExactly
	pairedByRuntimeDir
	pairedByWholeModule
)

// pairedWith looks for the justfile command that covers a CI gate.
//
// Exactly first: the same command in the same directory, in a recipe `just
// gate` reaches. Failing that, the same command in a directory the justfile
// computes at run time, which is what `just typecheck` does when it finds its
// tsconfig files in the tree rather than naming them. That match is real
// coverage and refusing it would report drift that does not exist, but it is
// weaker than the other, so it is counted and printed rather than folded in.
func pairedWith(g gate, others map[string]*entry, reachable map[string]bool) (pairing, string) {
	if e, ok := others[g.String()]; ok && anyReachable(e.blocks, reachable) {
		return pairedExactly, ""
	}
	if g.dir == "" {
		return notPaired, ""
	}
	for _, key := range sortedEntries(others) {
		e := others[key]
		if !e.gate.same(g) || !anyReachable(e.blocks, reachable) {
			continue
		}
		// The justfile's directory is a run-time value, so it may or may not
		// be this one, or CI's is and the justfile's is a literal. Either way
		// there is nothing left to compare.
		if e.gate.dir == unknownDir || g.dir == unknownDir {
			return pairedByRuntimeDir, key + ", in " + strings.Join(e.blocks, ", ")
		}
	}
	// Last: `go test ./...` in a directory runs every package under it, so it
	// covers `go test ./internal/cli` in the same directory. `just docexamples`
	// is that case, and CI's engine job runs the whole module.
	//
	// A third tier rather than a normalization, because normalizing the two
	// targets to one key would say they are the SAME gate in both directions,
	// which they are not: the narrow one does not cover the wide one. It is
	// counted and printed for the same reason pairedByRuntimeDir is. It is
	// real coverage and weaker than an exact match, and a reader should be
	// able to see which of the two they were given.
	for _, key := range sortedEntries(others) {
		e := others[key]
		if e.gate.kind != "gotest" || g.kind != "gotest" {
			continue
		}
		if e.gate.arg != "./..." || e.gate.dir != g.dir || !anyReachable(e.blocks, reachable) {
			continue
		}
		return pairedByWholeModule, key + ", in " + strings.Join(e.blocks, ", ")
	}
	return notPaired, ""
}

// gap describes one CI gate `just gate` does not cover, and says which of the
// three ways it does not.
type gap struct {
	ci     string
	reason string
}

func gapFor(g gate, key string, justGates map[string]*entry, reachable map[string]bool) gap {
	var elsewhere []string   // the same command, run in another directory
	var unreachable []string // the same gate, in a recipe `gate` never calls
	for _, k := range sortedEntries(justGates) {
		e := justGates[k]
		if !e.gate.same(g) {
			continue
		}
		if !anyReachable(e.blocks, reachable) {
			unreachable = append(unreachable, k+" in "+strings.Join(e.blocks, ", "))
			continue
		}
		elsewhere = append(elsewhere, k)
	}
	switch {
	case len(elsewhere) > 0:
		return gap{key, "the justfile runs this only in " + strings.Join(elsewhere, ", ")}
	case len(unreachable) > 0:
		return gap{key, "the justfile runs this in a recipe `just gate` never calls: " +
			strings.Join(unreachable, ", ")}
	default:
		return gap{key, "nothing in the justfile runs this"}
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// anyReachable reports whether any of the blocks a gate was found in is one
// `just gate` runs.
//
// A nil set means the question does not apply, which is the CI side: a step in
// a workflow that runs on a pull request runs, and there is no equivalent of a
// recipe nothing calls. Returning false there would make every CI gate look
// unreachable and the reverse comparison would report the entire justfile.
func anyReachable(blocks []string, reachable map[string]bool) bool {
	if reachable == nil {
		return true
	}
	for _, b := range blocks {
		if reachable[b] {
			return true
		}
	}
	return false
}

// The two lanes. `gate` is the fast lane that blocks a push; `gate-full` is
// every gate in both lanes and is the root of every reachability question.
const (
	fastGateRecipe = "gate"
	fullGateRecipe = "gate-full"
)

// fastLaneOutsideFull names every recipe the fast lane calls, directly or in
// its header, that the full lane does not reach. The fast lane is the subset
// that blocks a push, so anything it runs and gate-full does not is a gate the
// nightly run never checks.
func fastLaneOutsideFull(recipes []recipe, fullReachable map[string]bool) []string {
	if !hasRecipe(recipes, fastGateRecipe) {
		return []string{"(no `gate` recipe at all)"}
	}
	var out []string
	seen := map[string]bool{}
	for _, r := range recipes {
		if r.name != fastGateRecipe {
			continue
		}
		calls := append([]string{}, r.deps...)
		for _, line := range r.lines {
			for _, m := range justCall.FindAllStringSubmatch(line, -1) {
				calls = append(calls, m[1])
			}
		}
		for _, c := range calls {
			if seen[c] || fullReachable[c] {
				continue
			}
			seen[c] = true
			out = append(out, c)
		}
	}
	return out
}

// justCall matches one recipe calling another.
var justCall = regexp.MustCompile(`just ([a-z_][\w-]*)`)

// reachableFromGate returns the recipes `just gate-full` runs, directly or
// through another recipe. It is the root of every reachability question here,
// because gate-full is the one recipe that runs every gate in both lanes. The
// fast lane `gate` is a subset of it, checked by fastLaneOutsideFull.
//
// Both routes count: a dependency in the header, and a `just <name>` in the
// body, which is how the `gate` recipe itself calls everything so that it can
// keep going after one of them fails.
func reachableFromGate(recipes []recipe) map[string]bool {
	return reachableFrom(recipes, fullGateRecipe)
}

// reachableFrom is reachableFromGate from any root. The fast lane is held to
// the full lane by asking what the full lane reaches, so both answers come
// from the same walk.
func reachableFrom(recipes []recipe, root string) map[string]bool {
	byName := map[string]recipe{}
	for _, r := range recipes {
		byName[r.name] = r
	}

	reachable := map[string]bool{}
	queue := []string{root}
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		if reachable[name] {
			continue
		}
		reachable[name] = true
		r, ok := byName[name]
		if !ok {
			continue
		}
		queue = append(queue, r.deps...)
		for _, line := range r.lines {
			for _, m := range justCall.FindAllStringSubmatch(line, -1) {
				queue = append(queue, m[1])
			}
		}
	}
	return reachable
}

// recipeBlocks is the recipes as plain blocks, for scanning.
func recipeBlocks(recipes []recipe) []block {
	out := make([]block, 0, len(recipes))
	for _, r := range recipes {
		out = append(out, r.block)
	}
	return out
}

// gatesIn finds every gate on one line, given the directory that line runs in.
//
// The line arrives raw. Quoted spans are removed before the patterns run, so a
// command named inside a message is not read as a command being run, but the
// raw text is what `--prefix` and `-C` have to be read from: after the
// substitution `npx --prefix "$root"` is `npx --prefix ""`, which cannot be
// told apart from a directory this simply failed to parse.
func gatesIn(raw, dir string) []gate {
	line := quoted.ReplaceAllString(raw, `""`)
	var out []gate
	for _, re := range gatePatterns {
		for _, m := range re.FindAllStringSubmatch(line, -1) {
			// The anchor is part of m[0]; the command starts at "go", "npm",
			// "npx", "gofmt" or "node".
			whole := strings.TrimLeft(m[0], " \t;&|($")
			switch {
			// Both spellings, because ci.yml runs one of these as
			// `cd engine && go run ../tools/scanrepo ..`. Testing only the
			// `./` prefix here sent that line to the npm branch below, which
			// reads m[2] out of a match that has one group, and the tool
			// panicked rather than reporting anything at all.
			case strings.HasPrefix(whole, "go run ./tools/"),
				strings.HasPrefix(whole, "go run ../tools/"):
				out = append(out, gate{kind: "tool", arg: m[1]})
				if m[1] == "enginetest" {
					// This runner discovers the whole engine inventory and runs
					// each package once, isolating the storage timing package.
					// Its partition and failure propagation are mutation tested.
					out = append(out, gate{kind: "gotest", arg: "./...", dir: "engine"})
				}
			case strings.HasPrefix(whole, "go test"):
				out = append(out, gate{"gotest", normalizeTarget(m[2]), goDir(raw, dir)})
			case strings.HasPrefix(whole, "go vet"):
				out = append(out, gate{"govet", normalizeTarget(m[2]), goDir(raw, dir)})
			case strings.HasPrefix(whole, "go build"):
				// A build is covered by the tests that follow it, and the
				// edition boundary builds with flags this cannot usefully
				// compare. Recorded as one gate per directory rather than per
				// target.
				out = append(out, gate{"gobuild", "", goDir(raw, dir)})
			case strings.HasPrefix(whole, "gofmt -l"):
				out = append(out, gate{"gofmt", "", dir})
			case strings.Contains(whole, " run "):
				// `npm test` IS `npm run test`, so both spellings are the one
				// gate. Two keys for one command would report a gap the day CI
				// and the justfile happened to spell it differently.
				if m[2] == "test" {
					out = append(out, gate{"npm", "test", npmDir(raw, dir)})
					break
				}
				out = append(out, gate{"npm run", m[2], npmDir(raw, dir)})
			case strings.HasPrefix(whole, "node --test"):
				out = append(out, gate{"nodetest", "", dir})
			default:
				out = append(out, gate{"npm", m[2], npmDir(raw, dir)})
			}
		}
	}
	return out
}

// npmDir is where an npm command's package.json is: `--prefix X` if it names
// one, and otherwise the directory the line runs in.
func npmDir(raw, dir string) string {
	if m := npmPrefix.FindStringSubmatch(raw); m != nil {
		return joinDir(dir, normalizeDir(m[1]))
	}
	return dir
}

// goDir is the same for the go toolchain's `-C`.
//
// Read only from a line whose command is `go`, because `-C` means something
// else nearly everywhere else: `grep -C 3` asks for context lines, and a
// pattern that read it as a directory would move the shell somewhere the shell
// never went.
func goDir(raw, dir string) string {
	trimmed := strings.TrimLeft(raw, " \t(")
	if !strings.HasPrefix(trimmed, "go ") {
		return dir
	}
	if m := goChdir.FindStringSubmatch(raw); m != nil {
		return joinDir(dir, normalizeDir(m[1]))
	}
	return dir
}

var (
	npmPrefix = regexp.MustCompile(`--prefix[=\s]+([^\s;&|]+)`)
	goChdir   = regexp.MustCompile(`\s-C[=\s]+([^\s;&|]+)`)
)

// normalizeTarget reduces a Go package pattern to what is worth comparing.
//
// The directory the command ran in is compared separately and exactly; this is
// only about the pattern. A recursive subtree must retain its identity:
// testing secrets alone does not exercise the whole engine.
func normalizeTarget(target string) string {
	return strings.Trim(target, `"')`)
}

// uncalledByGate reports recipes that define a gate and that `just gate` never
// invokes, directly or through another recipe.
//
// It takes the same reachability set the pairing uses, so the two cannot
// disagree about what `just gate` runs. They did not have to agree before: a
// gate could be counted as covered because the command appeared somewhere in
// the justfile, while the recipe holding it was reported here as one nothing
// calls, and the passing sentence would still have claimed everything was
// reachable.
func uncalledByGate(recipes []recipe, reachable map[string]bool) []string {
	if !hasRecipe(recipes, fullGateRecipe) {
		return []string{"(no `gate-full` recipe at all)"}
	}

	// Recipes that `gate` does not call because the gate itself is exempt.
	// Kept apart from the convenience list below on purpose: a convenience is
	// something that is not a gate at all, and calling `vuln` one would be
	// untrue in the direction that matters. It is a gate; it runs in a workflow;
	// it is out of `gate` for the reason recorded in exemptFromGate.
	exemptRecipes := map[string]bool{
		// The engine suite on Windows, out of `gate` because it needs a
		// Windows machine. See exemptFromGate.
		"windows": true,
		// A dedicated-cluster proof, run by k8s-conformance.yml. A workstation
		// gate cannot safely create a cluster while other local work runs.
		// The result validator refuses missing or skipped behaviors; its tests
		// run before the isolated workflow attempts the real suite.
		"k8s-conformance": true,
		"vuln":            true,
		// The npm half of the same scan, out of `gate` for the same reason and
		// running in the same workflow.
		"npmaudit": true,
		// The getting started path end to end. It needs a daemon and takes
		// minutes, so it runs on a schedule rather than on every branch, the
		// same reasoning as the external link check: a check that costs
		// everybody ten minutes for a property that changes weekly is a check
		// people learn to skip.
		"walkthrough": true,
		// The disaster recovery drill. Same reasoning as walkthrough: it needs
		// a daemon, and it takes minutes because it really does take a dump,
		// create a database, restore into it, and interrogate the result
		// through the unprivileged role. It runs weekly in drill.yml. What IS
		// a function of the tree is the drill's own behaviour, and
		// `just test-web` covers that inside `gate`: the suite breaks a
		// restored database in each of the ways that matter and asserts the
		// drill notices.
		"drill": true,
		// The live certificate check. Its answer is not a function of the
		// tree: it asks two hostnames on the public internet what certificate
		// they are serving right now, so the same commit is green today and
		// red the morning a managed certificate fails to renew. That is the
		// case this exemption exists for, and it needs the network, which
		// `just gate` must not. It runs in deploy.yml after a publish, which
		// is the moment a lapsed certificate is worth knowing about. Run it by
		// hand with `just check-tls`.
		"check-tls": true,
		// Whether every recent commit on main carries a CI verdict. Out for
		// the same reason as check-tls: its answer is not a function of the
		// tree. It asks the GitHub API what CI concluded on each of main's
		// last commits, so the same commit is clean this hour and not clean
		// the next time somebody cancels a run, and it needs both the network
		// and a token. It runs in ci-watch.yml daily on main, which is where a watchdog over a branch's history
		// belongs. It gets no exemptFromGate entry because ci-watch.yml does
		// not run on pull requests, so it is not a gate this comparison sees
		// on the CI side at all, and an exemption naming it would be reported
		// stale. What IS a function of the tree is every decision the command
		// makes, and `go test ./tools/mainverdict` covers that inside
		// `just test-tools`, which `gate` runs: every conclusion GitHub can
		// report, the two that are verdicts and the eight that are not, a
		// running commit inside and outside the grace, and a commit past the
		// edge of the page reported as unread rather than as clean.
		"mainverdict": true,
		// The deployed route contract. The same shape as check-tls and out for
		// the same reason: its answer is not a function of the tree. It asks
		// the control plane that is running right now whether it serves the
		// routes the marketing site calls, so the same commit is green today
		// and red the moment the site publishes ahead of a control plane that
		// has not been promoted, which is the failure it exists for. It needs
		// the network, which `just gate` must not, and it runs in deploy.yml
		// immediately before the publish, which is the moment the answer can
		// still stop something. What IS a function of the tree is that the
		// inventory it reads is complete and names routes this repository
		// serves, and `just routecheck` covers that inside `gate`.
		"routecheck-deployed": true,
		// The live half of the origin check. Same reasoning as check-tls, and
		// the same shape: its answer is not a function of the tree. It asks
		// Azure which custom domains are bound to the Static Web App and asks a
		// deployed control plane to answer a real CORS preflight from each one,
		// so the same commit is green today and red the morning somebody binds
		// a hostname in the portal. That is the case it exists for. It needs a
		// signed in Azure CLI and the network, which `just gate` must not, and
		// it runs in deploy.yml after a publish. The half that IS a function of
		// the tree, hostnames.txt against the tfvars, is the `origincheck`
		// recipe and that one is in `gate`.
		"check-origins": true,
		// The deployed site smoke. The same shape again, and the same reason:
		// its answer is not a function of the tree. It opens the careers form
		// on the hostnames people actually type, fills it in with the
		// product's own agent, presses the button, and reads what the page
		// says came back, so the same commit is green today and red the
		// morning somebody binds a second custom domain the control plane has
		// never heard of. It needs the network and a browser, neither of which
		// `just gate` may need, and it runs on a schedule and after a deploy in
		// sitesmoke.yml, which is where drift arriving with no deploy at all
		// gets noticed. What IS a function of the tree is that the sentences it
		// waits for are still the ones this repository renders, and `just
		// sitesmoke` covers that inside `gate`.
		"sitesmoke-deployed": true,
	}

	// Recipes that are gates rather than conveniences. A recipe that mutates
	// (fmt, generate, db, stores, build, clean) is not something `gate` should
	// run. `stores` and `stores-down` are here for exactly the reason `db` and
	// `db-down` are: they start and remove the servers a suite needs, which is
	// setting up an answer rather than deciding one. What KEEPS them honest is
	// a gate and already runs inside `gate`, because the suites they serve fail
	// rather than skip under AF_REQUIRE_OBJECT_STORE.
	convenience := map[string]bool{
		"default": true, "setup": true, "db": true, "db-down": true, "deps": true,
		"stores": true, "stores-down": true,
		"supabase-db": true, "supabase-db-down": true,
		"build": true, "build-release": true, "test": true, "test-short": true,
		"fmt": true, "generate": true, "clean": true, "gate": true, "gate-full": true, "leaks": true,
		// Re-runs ONE package that `gate` already runs, and prints the note it
		// wrote. `go test ./compliance` in ee/engine is a strict subset of the
		// `go test ./...` that `just test-ee` runs inside `gate`, so `gate`
		// calling this as well would decide the same thing twice and add ten
		// minutes to every branch. It exists because the SOC 2 and HIPAA packs
		// are something a person is told is proven, and being told that is
		// worth one command to type and a document to read afterwards rather
		// than a package path to remember. Kept here rather than in
		// exemptFromGate for the reason that list records: an exemption says a
		// workflow runs a gate that `gate` does not, and that is not true of
		// this one. `gate` does run it.
		"compliance": true,
		// Produces the coverage profile that `coverage` then checks, which
		// makes it the same kind of thing as `generate`: it writes an artifact
		// rather than deciding anything. It is out of `gate` because it runs
		// the whole engine suite with -coverpkg and takes the better part of an
		// hour. `coverage`, which is the gate, IS in `gate`.
		"coverage-profile": true,
		// Turns this repository's commit hooks on. It writes to the clone's git
		// config, which is the definition of a convenience here, and the
		// property it helps with, that no commit is authored by somebody
		// else's address, is already a gate in CI that does not depend on anybody having run it.
		"hooks": true,
		// Creates the first privileged operator in a chosen live deployment.
		// Running account creation as part of a source check would be a write
		// to production, not verification. Its tests run inside test-web.
		"operator-init": true,
		// Merges a pull request. It writes to main, which is the furthest
		// thing there is from a check on a tree, and what it checks
		// first is already required by branch protection. `go test ./tools/prmerge` is what runs in `gate`.
		"merge": true,
		// Measures rather than decides. It produces the numbers this
		// repository is allowed to quote, writing a dated report per run, and
		// a measurement has no pass and no fail to contribute to a gate: the
		// answer is whatever the code currently does, which is the point of
		// taking it. What KEEPS the harness honest is a gate, and it already
		// is one: the assertions live in
		// engine/internal/fidelity/benchmark_test.go and in
		// engine/internal/db/pgurl/benchmark_test.go, both of which run inside
		// `just test-engine`, so a benchmark that stopped measuring what it
		// claims goes red there rather than being noticed by nobody. The
		// database half is also slow by construction, because it creates and
		// copies databases of the sizes it is asked for, and its answer moves
		// with the machine's load: a gate that cannot say no on a busy morning
		// is a gate people learn to ignore.
		"benchmark": true,
		// Measures rather than decides, the same as benchmark above, and it
		// takes two arguments for the reason it cannot be a gate: there is no
		// node size that is right for every reader, so a default would be an
		// invented figure carried into whatever the answer is quoted in. It
		// divides one node by one environment and prints the count, and a
		// count has no pass and no fail to contribute. What KEEPS it honest IS
		// a gate: engine/internal/capacity/capacity_test.go asserts the
		// arithmetic, including that an environment where any service named no
		// size is reported UNBOUNDED rather than given a flattering number,
		// and it runs inside `just test-engine`.
		"capacityplan": true,
		// The same rule as `benchmark`, for the same reason and with one of
		// its own. It measures what an unmodified vendor SDK reaches and what
		// each emulator image costs to start, and a measurement has no pass
		// and no fail to contribute to a gate. Its own half is separate
		// because it needs node, python and a working Docker daemon rather
		// than a database, and a gate that goes red because the daemon on
		// somebody's laptop is busy is a gate people learn to ignore. What
		// keeps IT honest is a gate: the surface it measures is asserted in
		// engine/pkg/emulator/gcp_test.go, which runs inside `just
		// test-engine`, so a declaration that stopped matching what the
		// harness measures goes red there.
		"benchmark-emulators": true,
	}

	var uncalled []string
	for _, r := range recipes {
		name := r.name
		if strings.HasPrefix(name, "_") || convenience[name] || exemptRecipes[name] || reachable[name] {
			continue
		}
		uncalled = append(uncalled, name)
	}
	sort.Strings(uncalled)
	return uncalled
}

func hasRecipe(recipes []recipe, name string) bool {
	for _, r := range recipes {
		if r.name == name {
			return true
		}
	}
	return false
}

// sortedEntries keeps every listing stable, so a failure reads the same twice.
func sortedEntries(m map[string]*entry) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "gatecheck: "+format+"\n", args...)
	os.Exit(1)
}

// exemptFromGate lists gates that a pull request workflow runs and that
// `just gate` deliberately does not, each with the reason.
//
// The bar for adding one is high, and "it is slow" is not on its own enough:
// `just gate` is the promise a contributor reads first, and every exemption
// makes it a slightly smaller promise. What qualifies is a gate whose answer is
// not a function of the tree, because that is the case where running it locally
// would not mean what the gate contract says it means.
//
// An exemption naming a gate no workflow runs fails the build. See the loop
// that fills `stale`.
var exemptFromGate = map[string]string{
	"tool wintest": "" +
		"It needs a Windows machine, and `just gate` runs on whatever machine " +
		"the contributor has. On macOS or Linux it would be the engine suite " +
		"again under another name, which `just test` already is; the point of " +
		"it is the platform, and no other machine can supply that. It runs on " +
		"every pull request in windows-tests.yml, as a required check. On a Windows " +
		"machine run it with `just windows`.",

	"tool prmerge": "" +
		"Its answer does not come from this repository. tools/prmerge asks the " +
		"GitHub API whether the field names it reads still exist, against a real " +
		"pull request, so its answer moves when gh or the API moves and it needs " +
		"the network, which `just gate` must not. It also needs a pull request to " +
		"point at, and `just gate` runs on a branch that may not have one. " +
		"It exists because the tool once asked `gh pr view` for a field called " +
		"`merged`, which does not exist, with 25 green tests behind it: every one " +
		"of them answered from a fixture the suite itself had written. What IS a " +
		"function of the tree is every decision the tool makes, and " +
		"`go test ./tools/prmerge` covers that inside `gate`, including that the " +
		"request and the struct ask for the same fields. " +
		"It runs on every pull request in ci.yml. Run it by hand with " +
		"`just merge <number> -check-fields`. " +
		"THIS EXEMPTION COVERS THE FIELD CHECK AND NOT THE WHOLE TOOL, and the " +
		"distinction matters now that the tool has a second read only mode. " +
		"`-check-attribution` reads commit messages out of a git range, needs no " +
		"network and no pull request, and its answer is entirely a function of " +
		"this tree, so it IS in `gate`, as `just attribution`. This key is the " +
		"tool rather than the flag, so that recipe pairs and this exemption " +
		"short circuits it; the exemption is therefore about the field check " +
		"alone and says so rather than reading as a blanket pass for anything " +
		"prmerge grows next.",

	"tool vulncheck": "" +
		"Its answer does not come from this repository. tools/vulncheck asks the " +
		"Go vulnerability database which known advisories are reachable from our " +
		"code, so the same commit is clean today and not clean tomorrow when an " +
		"advisory lands against a dependency it already had. A gate in `just gate` " +
		"is supposed to mean that a green run here is a green run there, and this " +
		"one cannot promise that in either direction. It also needs the network, " +
		"and `just gate` has to work on a plane. " +
		"It runs on every pull request and on a daily schedule in security.yml, " +
		"which is where a scan whose input is a moving database belongs. Run it by " +
		"hand with `just vuln`.",

	"tool npmaudit": "" +
		"The same reasoning as vulncheck's, for the JavaScript half. " +
		"tools/npmaudit asks the npm registry's advisory database what is known " +
		"against the packages in each lockfile, so its answer moves without the " +
		"tree moving, and it needs the network. What IS a function of the tree " +
		"is every decision the tool makes about a report, and `go test " +
		"./tools/npmaudit` covers it inside `gate`: a string element in npm's " +
		"`via` union does not become a phantom finding, an unaccepted advisory " +
		"fails, an expired acceptance fails, an acceptance that matches nothing " +
		"fails, npm refusing to run is told apart from a clean tree, and a " +
		"workspace member is not reported as uncovered. " +
		"It runs beside vulncheck in security.yml. Run it by hand with `just " +
		"npmaudit`.",
	"tool dogfood": "" +
		"Its input is not in the tree either, and it is not one thing. tools/dogfood " +
		"runs the product against itself: it needs a container runtime, a staging " +
		"database to copy, a browser, and about twenty minutes, and what it " +
		"produces is a report about the product rather than a verdict on the diff. " +
		"`just gate` has to work on a plane and has to finish while somebody is " +
		"still looking at it, and this does neither. " +
		"What IS a function of the tree is the harness's own behaviour, and " +
		"`go test ./tools/dogfood` covers it inside `just test-tools`, which " +
		"`gate` runs: that the budgets are well formed, that a phase is timed " +
		"from the events that bound it, and that a run with a leak is not green. " +
		"It runs on every pull request and nightly in dogfood.yml, which is where " +
		"a check whose input is a live environment belongs.",

	"tool azguard": "" +
		"Its answer is a property of the SUBSCRIPTION, not of the tree. " +
		"`azguard region` asks Azure whether a region can actually create this " +
		"stack's PostgreSQL flexible server, and that is a third gate beyond " +
		"quota and Azure Policy which neither a plan nor a policy can see: " +
		"eastus returns supportedServerVersions: [] with \"Provisioning is " +
		"restricted in this region\", and an apply there got twenty six of " +
		"twenty seven resources in before finding out. The same question " +
		"answered on a laptop with no cloud account is not an answer, and " +
		"`just gate` has to work on a plane. " +
		"What IS a function of the tree is the decision the tool makes about a " +
		"capability document, and `go test ./tools/azguard` covers it inside " +
		"`gate`: the restricted-region document is refused with Azure's own " +
		"reason quoted, an unavailable version and an unavailable SKU are " +
		"refused, four separate ways of not knowing are each refused rather " +
		"than passed, and a positive control asserts a good region IS allowed " +
		"so that a guard which refuses everything cannot pass the suite. " +
		"It runs in infra.yml's plan job, which has a credential.",
	"npm run seed in ?": "" +
		"The same seed, run from the pull request's BASE commit rather than the " +
		"head. dogfood.yml checks the base out into a worktree under the " +
		"runner's temp directory and runs its seeder there, so that the head's " +
		"migrations meet a copy that predates them, which is the ordering a " +
		"customer's golden always produces and the one this job had never " +
		"rehearsed: migration 0037 broke every real twin for two days while " +
		"this job stayed green. The directory is named at run time by the " +
		"checkout step, which is why this check reads it as `?`. Not a gate " +
		"for the reason the entry below gives.",
	"npm run seed in web": "" +
		"It is not a gate. `npm run seed --workspace @antifailure/db` writes the " +
		"fixture rows a dogfood run then drives the product against, so it is " +
		"setup for `tool dogfood` rather than a verdict on the diff: it asserts " +
		"nothing about the tree and there is no version of it that can fail " +
		"because a change was wrong. It runs in dogfood.yml, in the step before " +
		"the one that starts the run, and `just gate` seeding a database on " +
		"somebody's laptop would be a side effect rather than a check. " +
		"What IS a function of the tree is the schema those rows are inserted " +
		"against, and `just test-web` covers that inside `gate`: the migrations " +
		"run and the suites read what they wrote.",

	"tool tfsecignores": "" +
		"It needs a scanner this repository does not carry. tools/tfsecignores " +
		"asks tfsec what is failing with every inline suppression disabled, so " +
		"that an ignore which no longer suppresses anything can be told from one " +
		"that does, and tfsec is a pinned release asset infra.yml downloads and " +
		"checksums rather than a dependency in tools/go.mod. A laptop with no " +
		"tfsec on it would have to fetch one, and `just gate` has to work on a " +
		"plane. " +
		"What IS a function of the tree is every decision the tool makes about a " +
		"directive, and `go test ./tools/tfsecignores` covers it inside `gate`: " +
		"an ignore with no expiry is refused, an ignore with no reason written " +
		"above it is refused, an expired one fails, one that suppressed nothing " +
		"fails, a rule that merely PASSED is not counted as suppressed, a " +
		"suppression in one file does not cover an ignore in another, a scanner " +
		"that printed nothing is an error rather than an empty result, and a " +
		"positive control asserts a live ignore IS accepted so that a checker " +
		"which refuses everything cannot pass the suite. " +
		"It runs on every pull request touching infra/ in infra.yml, in the step " +
		"before the scan it governs.",

	"tool cost": "" +
		"Its input is not in the tree. tools/cost reads a Terraform plan, and a " +
		"plan only exists after authenticating to Azure and resolving every " +
		"resource against a live subscription, so there is nothing for it to read " +
		"on a laptop with no cloud account. The engine is meant to run without " +
		"one, and `just gate` has to work on a plane. " +
		"What IS a function of the tree is the estimator's own behaviour, and that " +
		"is covered by `go test ./tools/cost`, which `just test-tools` runs inside " +
		"`gate`: it asserts the pricing file parses, that a known SKU is priced " +
		"from it, and that an unrecognised resource is reported UNKNOWN rather " +
		"than silently costed at zero. " +
		"It runs on every pull request touching infra/ in infra.yml, against the " +
		"plan produced there, with --budget so an over-budget plan fails.",

	"tool planguard": "" +
		"Its input is not in the tree, for the same reason tools/cost's is not. " +
		"planguard reads a Terraform plan and the whole of its question is about " +
		"what the RECORDED STATE holds that the configuration no longer declares, " +
		"so it needs the real state blob and not merely a cloud account. It " +
		"refuses a plan made without one rather than passing it, which is the " +
		"point: a plan from an empty state shows every resource as a create and " +
		"cannot contain a destroy, so a green result from a laptop would be a " +
		"check that examined nothing. " +
		"What IS a function of the tree is every rule it applies, and `go test " +
		"./tools/planguard` covers each one inside `gate`: an unacknowledged " +
		"destroy is refused, a replace counts as a destroy, an acknowledged one " +
		"passes, an acknowledgement with no expiry or no reason is not a " +
		"decision, an expired one has lapsed, one that matched nothing is stale, " +
		"a plan with no managed resources in its prior state is refused rather " +
		"than passed, and a plan it cannot parse is an error rather than an empty " +
		"result. " +
		"It runs on every pull request touching infra/ in infra.yml, against both " +
		"the staging and the production plan produced there, and only when those " +
		"plans were made against the real state.",
}

// exemptFromCI lists gates that `just gate` runs and that no pull request
// workflow runs, each with the reason it cannot.
//
// The bar is the mirror of exemptFromGate's and it is just as high. A gate here
// is one a pull request is NOT held to, so the property it guards is guarded by
// whoever remembered to run the command. What qualifies is a gate whose answer
// is not a function of what CI has: a check on a developer's own working copy,
// or one that needs an artifact CI has no way to produce inside the run.
//
// An exemption naming a gate `just gate` does not run fails the build. See the
// loop that fills `staleCI`.
var exemptFromCI = map[string]string{
	"tool installcheck": "" +
		"On CI it could only ever be a tautology. tools/installcheck compares a " +
		"working copy's node_modules against the lockfile beside it, and every " +
		"job that has a node_modules got it from `npm ci` against that same " +
		"lockfile minutes earlier, so the answer on a runner is yes by " +
		"construction. It runs with --drift-only in `gate` for the same reason: " +
		"a workspace nobody has installed is reported and does not fail, and on a " +
		"fresh checkout that is all of them. " +
		"The failure it exists for is a laptop's, not a runner's: a week of www " +
		"work was verified with www/node_modules holding Next 15.5.23 against a " +
		"lockfile pinning 16.3.3, and every build, every SEO assertion and a whole " +
		"prose sweep answered in good faith about the wrong major version. That " +
		"cannot happen on a runner that installs from the lockfile each time. " +
		"What IS a function of the tree is whether the lockfile and package.json " +
		"agree, and CI checks that on every job by running `npm ci`, which fails " +
		"when they have drifted.",

	"tool coverage": "" +
		"Its INPUT cannot be produced inside a pull request run, and that is a " +
		"cost decision rather than a property of the tree, so this exemption is " +
		"recording a real hole rather than explaining it away. " +
		"tools/coverage reads .gate-reports/coverage.out, which `just " +
		"coverage-profile` writes by running the whole engine suite with " +
		"-coverpkg over the module, against a Docker daemon and a Postgres, for " +
		"the better part of an hour. No pull request workflow produces that " +
		"profile, so no pull request workflow can run this, and the per package " +
		"thresholds in the build plan's C.5 are therefore NOT enforced on a " +
		"branch: they are enforced by whoever runs `just coverage-profile` and " +
		"`just coverage` by hand. " +
		"Wiring it in means paying for that hour on every push, which is a " +
		"maintainer's call and not this tool's. Until somebody makes it, this " +
		"entry is the only place that says out loud which gate a green pull " +
		"request does not include.",
}

// sortedCIExemptions keeps the failure output stable, as sortedExemptions does
// for the other direction.
func sortedCIExemptions() []string {
	out := make([]string, 0, len(exemptFromCI))
	for k := range exemptFromCI {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// workflowSet is the workflows that run on a pull request, kept with their
// names so a failure can say which file a gate came from.
type workflowSet struct {
	paths   []string
	sources []string
}

func (w workflowSet) names() []string { return w.paths }

// sortedExemptions keeps the failure output stable. sortedEntries works on the
// gate sets, which carry a gate each; this map carries reasons.
func sortedExemptions() []string {
	out := make([]string, 0, len(exemptFromGate))
	for k := range exemptFromGate {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// blocks is every step of every workflow, read one file at a time.
//
// One file at a time matters: the sources used to be joined into a single
// string and scanned line by line, which is fine while a gate is only a
// command, and wrong the moment a directory is attached to one. Concatenated,
// the last step of ci.yml and the first step of dogfood.yml are adjacent lines,
// and a `cd` in one would carry into the other.
func (w workflowSet) blocks() []block {
	var out []block
	for i, source := range w.sources {
		out = append(out, workflowBlocks(w.paths[i], source)...)
	}
	return out
}

// runsOnPullRequest matches a `pull_request` trigger at the top level of a
// workflow's `on:` block.
//
// Deliberately approximate, in the same spirit as the rest of this file, but
// approximate in the safe direction: a workflow this fails to recognise is one
// whose gates go unchecked, so the match is loose rather than strict, and the
// empty-set check in main catches the case where it stops matching anything.
var pullRequestTrigger = regexp.MustCompile(`(?m)^\s{2,}pull_request:`)

// readWithoutPullRequestTrigger names the workflows that are read even though
// they have no pull_request trigger of their own, because their gates are part
// of what a pull request runs or of what `just gate` must still cover.
//
// nightly.yml is the slow lane: no pull request waits on it, but the justfile
// comparison has to see the gates it carries, or a gate only nightly.yml runs
// would look like one nothing in CI runs.
//
// dogfood.yml runs on every pull request through ci.yml's call, not through a
// trigger of its own. Without this entry its gates drop out of the comparison
// and the exemptions that name them describe gates nothing runs.
var readWithoutPullRequestTrigger = map[string]string{
	"nightly.yml": "the slow lane, read so the justfile comparison sees its gates",
	"dogfood.yml": "called by ci.yml on every pull request, so its gates run on one",

	"dogfood-suites.yml": "called by ci.yml on every pull request, as dogfood.yml is",
	"dogfood-engine.yml": "called by ci.yml on every pull request that changes more than the website",
	"dogfood-runner.yml": "called by ci.yml on every pull request, as dogfood.yml is",
}

func pullRequestWorkflows(dir string) (workflowSet, error) {
	var set workflowSet

	entries, err := os.ReadDir(dir)
	if err != nil {
		return set, err
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || (!strings.HasSuffix(name, ".yml") && !strings.HasSuffix(name, ".yaml")) {
			continue
		}
		path := filepath.Join(dir, name)
		body, err := os.ReadFile(path)
		if err != nil {
			return set, err
		}
		if _, listed := readWithoutPullRequestTrigger[name]; !pullRequestTrigger.Match(body) && !listed {
			continue
		}
		set.paths = append(set.paths, name)
		set.sources = append(set.sources, string(body))
	}
	return set, nil
}
