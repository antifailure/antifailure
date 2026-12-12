package cli

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/runnerpath"
)

// The runner is a separate program in a separate language, and installing it
// is the one rough edge between a checkout and a working check.
//
// It is a copy rather than a download, because the source that ships with a
// release is the source that release was tested with. Fetching it separately
// would let the two drift, and a runner one version ahead of the engine that
// speaks to it is a failure nobody can read.

// RunnerHome is where the runner is installed.
//
// The target and the search that has to find it afterwards are one fact, so
// they are kept in one place. This used to be spelled out here and again in
// the orchestrator, which is how the two searches came to disagree.
func RunnerHome() (string, error) {
	return runnerpath.Home()
}

// RunnerCheckJSON is the machine readable result of af runner check.
//
// Per check rather than one boolean, because "complete: false" was all a
// caller got and it does not say whether node is missing, the dependencies are,
// or there is no runner at all, which are three different things to do next.
type RunnerCheckJSON struct {
	Path string `json:"path"`
	Node string `json:"node"`
	// Verdict is ready, blocked or undetermined. Read this rather than
	// Complete when the difference between "no" and "I could not tell"
	// matters, which for anything deciding whether to start a run it does.
	Verdict RunnerVerdict `json:"verdict"`
	// Complete is true only for a ready verdict.
	//
	// It used to be true for an undetermined one as well, because it was
	// computed as "nothing proved a blockage". A runner whose package.json
	// could not be parsed was reported complete, and a script reading this
	// field was told a tree nobody could inspect was fine.
	Complete bool `json:"complete"`
	// Unanswered names the deciding questions that went unanswered, empty
	// unless Verdict is undetermined. A caller that has to act on this needs
	// to know WHICH question, and re-deriving it from Checks means knowing
	// which of them decide.
	Unanswered []string              `json:"unanswered,omitempty"`
	Checks     []RunnerCheckItemJSON `json:"checks"`
}

// RunnerCheckItemJSON is one question and its answer.
type RunnerCheckItemJSON struct {
	Name   string `json:"name"`
	Result string `json:"result"` // ok, fail, warn or skip
	Detail string `json:"detail"`
	Remedy string `json:"remedy,omitempty"`
}

// RunnerInstallJSON is the machine readable result.
//
// Dependencies says how they were resolved rather than only that they were,
// because "installed" is true of both a pinned tree and one npm resolved from
// the ^ ranges this morning, and those are different trees.
type RunnerInstallJSON struct {
	Path         string `json:"path"`
	Files        int    `json:"files"`
	Node         string `json:"node"`
	Browser      string `json:"browser"`
	Dependencies string `json:"dependencies"` // locked or unlocked
	Complete     bool   `json:"complete"`
}

func newRunnerCommand(e *Env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "runner",
		Short: "Install and check the agent runner",
		Long: strings.TrimSpace(`
The runner drives a real browser, so it is a separate program in a separate
language. It is installed from a copy that ships with this engine rather than
downloaded, because the source a release was tested with is the source that
release should run.`),
	}
	cmd.AddCommand(newRunnerInstallCommand(e))
	cmd.AddCommand(newRunnerCheckCommand(e))
	return cmd
}

func newRunnerInstallCommand(e *Env) *cobra.Command {
	var from string
	var skipBrowser bool
	cmd := &cobra.Command{
		Use:   "install",
		Short: "Put the runner where af test will find it",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			source, err := runnerSource(e, from)
			if err != nil {
				return err
			}
			target, err := RunnerHome()
			if err != nil {
				return aferrors.Wrap(err, aferrors.AFAGT004, "detail", err.Error())
			}

			e.Out.Section("Installing the runner")
			copied, err := copyTree(source, target)
			if err != nil {
				return aferrors.Wrap(err, aferrors.AFAGT004,
					"detail", fmt.Sprintf("copying %s to %s: %v", source, target, err))
			}
			e.Out.Printf("  %d files copied to %s\n", copied, target)

			// The dependencies and the browser are downloaded here rather than
			// on the first run, because the first run is somebody's pull
			// request check and a two minute download inside it looks like a
			// hang.
			locked, err := installDependencies(cmd.Context(), e, target)
			if err != nil {
				return err
			}

			browser := "skipped"
			if !skipBrowser {
				if err := runIn(cmd.Context(), target, "npx", "playwright", "install", "chromium"); err != nil {
					// Not fatal. The runner is installed and usable the moment
					// a browser arrives, and a failed download here should not
					// undo the rest.
					e.Out.Printf("  %s the browser could not be downloaded: %v\n",
						e.Out.S(StyleWarn, SymbolWarn), err)
					browser = "failed"
				} else {
					browser = "chromium"
					e.Out.Println("  chromium installed")

					// Prove the browser can actually launch.
					proof := probeBrowser(cmd.Context(), target)
					switch proof.State {
					case "failed":
						e.Out.Printf("  %s chromium was installed but cannot start: %s\n",
							e.Out.S(StyleWarn, SymbolWarn), proof.Reason)
						for _, lib := range proof.Missing {
							e.Out.Printf("    missing: %s\n", lib)
						}
						e.Out.Printf("  %s\n", proof.Remedy)
						return browserStartError(proof)
					case "launched":
						e.Out.Println("  chromium launches (checked by opening a blank page)")
					case "unknown":
						// Say nothing extra, behave as before.
					}
				}
			}

			node := nodeVersion(cmd.Context())
			if e.Out.Format == FormatJSON {
				return e.Out.JSON(RunnerInstallJSON{
					Path: target, Files: copied, Node: node,
					Browser: browser, Dependencies: lockState(locked),
					Complete: browser == "chromium",
				})
			}
			e.Out.Printf("\n  Ready. %s will find it without a flag.\n", e.Out.S(StyleBold, "af test"))
			return nil
		},
	}
	cmd.Flags().StringVar(&from, "from", "", "Copy from this directory rather than the one beside the engine")
	cmd.Flags().BoolVar(&skipBrowser, "skip-browser", false, "Do not download the browser")
	return cmd
}

// browserStartError is the error af runner install returns when the browser
// downloaded but will not launch. It is AF-AGT-025 and not AF-AGT-004: the
// runner is found and installed, so "could not be found" was the wrong claim,
// and the remedy is the one the proof worked out (the missing libraries and
// the command that installs them), not a repeat of the install command the
// reader just ran.
func browserStartError(proof browserProof) error {
	return aferrors.Coded(aferrors.AFAGT025,
		"detail", proof.Reason,
		"next_step", proof.Remedy)
}

// installDependencies resolves the runner's dependencies, and reports whether
// the tree it produced is the one the release was tested with.
//
// `npm install` was what this ran, and it resolves the ^ ranges in package.json
// afresh every time. playwright ^1.49.0 was 1.49.0 when the runner was written
// and is whatever npm serves today, so two people installing one release of
// Antifailure got two different browsers driving their tests, and a failure one
// of them saw was not reproducible by the other. `npm ci` installs exactly what
// package-lock.json names and refuses if the lockfile and the manifest
// disagree, which is the whole point of shipping the lockfile.
//
// The fallback is deliberately loud rather than silent. A source tree with no
// lockfile still installs, because refusing would strand somebody pointing
// --from at a checkout they are editing, but it says the tree is not pinned
// instead of printing the same "dependencies installed" line for both. A
// message that reads the same whether or not the guarantee holds is how nobody
// finds out it stopped holding.
func installDependencies(ctx context.Context, e *Env, target string) (locked bool, err error) {
	lockfile := filepath.Join(target, "package-lock.json")
	if _, statErr := os.Stat(lockfile); statErr == nil {
		if runErr := runIn(ctx, target, "npm", "ci", "--no-audit", "--no-fund"); runErr != nil {
			return false, aferrors.Wrap(runErr, aferrors.AFAGT004,
				"detail", "npm ci failed: "+runErr.Error())
		}
		e.Out.Println("  dependencies installed, pinned by package-lock.json")
		return true, nil
	}
	if runErr := runIn(ctx, target, "npm", "install", "--no-audit", "--no-fund"); runErr != nil {
		return false, aferrors.Wrap(runErr, aferrors.AFAGT004,
			"detail", "npm install failed: "+runErr.Error())
	}
	e.Out.Printf("  %s dependencies installed, and NOT pinned: %s has no package-lock.json,\n"+
		"    so npm resolved the version ranges in package.json as they are today. Another\n"+
		"    machine installing the same release can get a different tree.\n",
		e.Out.S(StyleWarn, SymbolWarn), target)
	return false, nil
}

// lockState is the JSON spelling of the same fact.
func lockState(locked bool) string {
	if locked {
		return "locked"
	}
	return "unlocked"
}

// runnerCheck is one question this command can answer about the runner, and
// the answer it got.
//
// The remedy travels with the finding rather than being printed once at the
// end, because the old command printed "Install it with: af runner install"
// under every failure, including a missing node, where installing again does
// nothing.
type runnerCheck struct {
	label  string
	symbol string
	detail string
	remedy string
	// decides marks a question whose answer settles whether af test can run.
	//
	// It used to be spelled `blocker` and set only on the branches that had
	// PROVED a failure, and the verdict was computed from it as "no blocker,
	// therefore ready". That reads as an answer and is not one. A runner whose
	// package.json cannot be parsed produces a dependencies line of `skip`, no
	// blocker was set because nothing was proved, and `af runner check`
	// reported complete about a tree it had just said it could not read.
	//
	// The field names the QUESTION rather than the answer, so the three cases
	// stay apart: a deciding question answered ok is readiness, answered fail
	// is a blockage, and not answered at all is neither. The browser decides
	// only when it has been proved unable to start: that is a blockage, because
	// af test would fail every workflow in it. A browser nobody could look at
	// does not make the whole verdict unknown.
	decides bool
}

// RunnerVerdict is what af runner check concluded, in three states rather than
// two.
//
// `complete: true` and `complete: false` cannot express "I could not tell",
// and the boolean was being derived in a way that folded the third case into
// the first. Two of the states below are the two the boolean had; the third is
// the one it was quietly reporting as ready.
type RunnerVerdict string

const (
	// VerdictReady means every deciding question was asked and answered ok.
	VerdictReady RunnerVerdict = "ready"
	// VerdictBlocked means one of them was answered, and the answer was no.
	VerdictBlocked RunnerVerdict = "blocked"
	// VerdictUndetermined means one of them could not be answered, so nothing
	// is claimed either way. It beats nothing and loses to a proven blockage:
	// a reader with a real failure in front of them should be told about the
	// failure, not about the question that went unasked beside it.
	VerdictUndetermined RunnerVerdict = "undetermined"
)

// runnerVerdict reduces the findings to one of three answers.
//
// Blocked wins over undetermined deliberately. Both mean "do not proceed", and
// between them the actionable one is the proof.
func runnerVerdict(results []runnerCheck) RunnerVerdict {
	verdict := VerdictReady
	for _, r := range results {
		if !r.decides {
			continue
		}
		switch r.symbol {
		case SymbolFail:
			return VerdictBlocked
		case SymbolSkip:
			verdict = VerdictUndetermined
		}
	}
	return verdict
}

// unanswered names the deciding questions that could not be answered, so a
// refusal can say what it did not look at rather than only that it gave up.
func unanswered(results []runnerCheck) []string {
	var out []string
	for _, r := range results {
		if r.decides && r.symbol == SymbolSkip {
			out = append(out, r.label+": "+r.detail)
		}
	}
	return out
}

// checkRunner answers what it can about an installed runner without executing
// any of it.
//
// The version this replaced stat'ed src/main.ts and called that "ok runner".
// install.sh put the runner SOURCE at that path, so on every machine installed
// with curl | sh this command reported ok on a tree with no node_modules, and
// the real failure surfaced four steps later inside af test as a node error
// about a module it could not resolve. A check somebody runs specifically to
// find out whether the thing works must fail on that tree.
//
// So it reads the runner's own package.json and asks the three questions that
// tree fails, plus the browser, which it reports separately because af runner
// install treats a failed browser download as non fatal and af test returns
// unverified rather than a wrong answer without one.
//
// What it deliberately does NOT claim: that the runner executes. Knowing that
// needs node, a process, and a browser launch, which is what af test is. The
// browser line says "not checked" rather than "ok" wherever the cache location
// cannot be determined, because answering ok about something unexamined is the
// defect being fixed rather than a smaller version of it.
func checkRunner(ctx context.Context, target string) []runnerCheck {
	state := runnerpath.Inspect(target)
	out := []runnerCheck{}

	if !state.Exists() {
		return append(out, runnerCheck{
			label: "runner", symbol: SymbolFail,
			detail:  "no runner at " + target,
			remedy:  "Install it with: af runner install",
			decides: true,
		})
	}
	out = append(out, runnerCheck{label: "runner", symbol: SymbolOK, detail: target, decides: true})
	depCheck := dependencyCheck(state)
	out = append(out, depCheck)
	out = append(out, nodeCheck(nodeVersion(ctx), state))
	out = append(out, browserCheck())

	// Prove the browser can actually launch, but only when dependencies are ok.
	// A browser that launches decides nothing; one that proves it cannot start
	// blocks the verdict. A browser that could not be looked at stays unknown
	// and is said nothing about here.
	if depCheck.symbol == SymbolOK {
		proof := probeBrowser(ctx, target)
		switch proof.State {
		case "launched":
			out = append(out, runnerCheck{
				label:   "browser launch",
				symbol:  SymbolOK,
				detail:  "chromium launched headless and opened a blank page",
				decides: false,
			})
		case "failed":
			// A browser that cannot start is a blockage: af test would run every
			// workflow in it and fail. af doctor keeps this as a warning.
			missing := ""
			if len(proof.Missing) > 0 {
				missing = "; missing: " + strings.Join(proof.Missing, ", ")
			}
			out = append(out, runnerCheck{
				label:   "browser launch",
				symbol:  SymbolFail,
				detail:  proof.Reason + missing,
				remedy:  proof.Remedy,
				decides: true,
			})
		case "unknown":
			// Say nothing extra, behave as before.
		}
	}
	return out
}

// passedOverChecks names the runners nearer than the one being reported on
// that a run would go past, and why.
//
// Without these lines the command would answer about ~/.antifailure/runner
// while standing in a checkout whose own runner/ is the thing the reader is
// editing, and say nothing about the difference. Reporting the truth about a
// directory the reader did not mean is how this went wrong in the first place.
//
// A warning rather than a failure, because the run does work: it uses the one
// below. The remedy deliberately does not say af runner install, which
// populates ~/.antifailure/runner and would not touch this directory.
func passedOverChecks(passed []runnerpath.State) []runnerCheck {
	out := make([]runnerCheck, 0, len(passed))
	for _, p := range passed {
		out = append(out, runnerCheck{
			label:  "passed over",
			symbol: SymbolWarn,
			detail: p.Dir + " " + p.Why() + ", so af test goes past it",
			remedy: "If that is the runner you meant to run, install its dependencies: " +
				"npm ci in " + p.Dir,
		})
	}
	return out
}

// runnerToCheck is the runner this command should report on: the one a run
// started in dir would use.
//
// It used to be ~/.antifailure/runner unconditionally, which is where
// af runner install puts its copy and NOT where a run looks first. On
// 2026-09-05 the walkthrough installed a runner, was told by this command that
// the runner was ready, and then died in the next command because the run had
// taken the checkout's runner/ instead. Both answers were true about the
// directory each looked at, and nothing compared them.
//
// When nothing runnable was found, the nearest runner IN THE CHECKOUT is
// reported instead, so the reader is told what is wrong with the tree they
// have rather than that a path they have never heard of is empty.
//
// Only the checkout's. A release keeps its runner source at
// $PREFIX/share/antifailure/runner and expects af runner install to resolve it
// somewhere else, so on a machine that has installed af and not yet run that
// command there is always a blocked runner there. Reporting on it would answer
// the commonest first run of all with "node_modules is missing" under a path
// nobody has heard of, when the true and useful answer is that the runner has
// not been installed yet. So that case falls through to Home, whose finding is
// "no runner at ~/.antifailure/runner" and whose remedy is the command the
// installer already printed.
func runnerToCheck(dir string) (target string, passedOver []runnerpath.State, err error) {
	choice := runnerpath.Choose(dir)
	if choice.Runner.Exists() {
		return choice.Runner.Dir, choice.InCheckout(), nil
	}
	if reported := choice.InCheckout(); len(reported) > 0 {
		// The nearest one is the subject of the report, so it is dropped from
		// the list of ones gone past. Printing it in both places describes a
		// machine that does not exist.
		return reported[0].Dir, reported[1:], nil
	}
	home, err := RunnerHome()
	if err != nil {
		return "", nil, aferrors.Wrap(err, aferrors.AFAGT004, "detail", err.Error())
	}
	return home, nil, nil
}

// dependencyCheck is the one that would have caught the reproduced tree.
//
// Every declared dependency has to have a directory under node_modules. The
// directory existing on its own is not enough: an interrupted npm install
// leaves one behind, and a check that stops at "node_modules is there" is the
// same shape of lie as the one that stopped at "src/main.ts is there".
//
// The reading is runnerpath.Inspect's, not a second one written here. The
// search a run uses has to skip a runner that cannot resolve its dependencies,
// and this has to report the same fact about the same directory. Two readings
// that agree today are two readings that can disagree tomorrow, and the
// symptom last time was a check reporting ready about a tree the run never used.
func dependencyCheck(s runnerpath.State) runnerCheck {
	// A manifest that could not be read is a question this did not answer.
	// Answering ok anyway is the defect being fixed rather than a smaller
	// version of it.
	if s.Undetermined != "" {
		return runnerCheck{
			label: "dependencies", symbol: SymbolSkip,
			detail:  "not checked: " + s.Undetermined,
			decides: true,
		}
	}
	if s.NoModules && s.Declared > 0 {
		return runnerCheck{
			label: "dependencies", symbol: SymbolFail,
			detail:  "node_modules is missing",
			remedy:  "Install them with: af runner install",
			decides: true,
		}
	}
	if len(s.Missing) > 0 {
		return runnerCheck{
			label: "dependencies", symbol: SymbolFail,
			detail:  "missing " + strings.Join(s.Missing, ", "),
			remedy:  "Install them with: af runner install",
			decides: true,
		}
	}
	// Present is not the same as pinned, and this command exists because
	// "present" was being reported as readiness once already. A tree installed
	// from a release archive that shipped no lockfile has every dependency and
	// no idea which versions they are, so it says so rather than reporting the
	// same ok as a pinned one. A warning rather than a failure: the runner does
	// run, it just runs something nobody chose.
	if !s.Pinned {
		return runnerCheck{
			label: "dependencies", symbol: SymbolWarn,
			detail: fmt.Sprintf("%d declared, all present, and not pinned: no package-lock.json",
				s.Declared),
			remedy:  "Reinstall from a release that ships the lockfile: af runner install",
			decides: true,
		}
	}
	return runnerCheck{
		label: "dependencies", symbol: SymbolOK,
		detail:  fmt.Sprintf("%d declared, all present, pinned by package-lock.json", s.Declared),
		decides: true,
	}
}

// nodeCheck compares against the range the runner declares rather than only
// reporting what it found. The old line printed the version and called it ok,
// so a node too old to run the runner passed a check named after readiness.
func nodeCheck(found string, s runnerpath.State) runnerCheck {
	want := s.Node
	if found == "" {
		detail := "not found"
		if want != "" {
			detail = "not found; the runner needs " + want
		}
		return runnerCheck{
			label: "node", symbol: SymbolFail, detail: detail,
			remedy:  "Install node from https://nodejs.org, then run af runner check again.",
			decides: true,
		}
	}
	// A requirement nobody could read is not a requirement that was met. The
	// dependencies line already says the manifest could not be read; saying ok
	// here would quietly claim this node was compared against something.
	if s.Undetermined != "" {
		return runnerCheck{
			label: "node", symbol: SymbolSkip,
			detail:  found + ", not checked against a requirement: " + s.Undetermined,
			decides: true,
		}
	}
	if want == "" {
		return runnerCheck{label: "node", symbol: SymbolOK, detail: found, decides: true}
	}
	ok, comparable := nodeSatisfies(found, want)
	if !comparable {
		// An unparsed range is reported as unparsed. Treating it as satisfied
		// would put this back where it started.
		return runnerCheck{
			label: "node", symbol: SymbolSkip,
			detail:  found + ", against an unreadable requirement of " + want,
			decides: true,
		}
	}
	if !ok {
		return runnerCheck{
			label: "node", symbol: SymbolFail,
			detail:  found + ", and the runner needs " + want,
			remedy:  "Upgrade node to " + want + ", then run af runner check again.",
			decides: true,
		}
	}
	return runnerCheck{
		label: "node", symbol: SymbolOK,
		detail:  found + ", which satisfies " + want,
		decides: true,
	}
}

// nodeSatisfies handles the one range shape the runner declares, ">=x.y[.z]".
// Anything else reports as not comparable rather than as satisfied, because a
// range this cannot read is a question it did not answer.
func nodeSatisfies(found, want string) (ok bool, comparable bool) {
	spec, hasPrefix := strings.CutPrefix(strings.TrimSpace(want), ">=")
	if !hasPrefix {
		return false, false
	}
	got, gotOK := parseVersion(strings.TrimPrefix(found, "v"))
	min, minOK := parseVersion(strings.TrimSpace(spec))
	if !gotOK || !minOK {
		return false, false
	}
	for i := range got {
		if got[i] != min[i] {
			return got[i] > min[i], true
		}
	}
	return true, true
}

// parseVersion reads major, minor and patch, defaulting the parts a range like
// ">=22.6" leaves out.
func parseVersion(v string) ([3]int, bool) {
	var out [3]int
	parts := strings.Split(v, ".")
	if len(parts) == 0 || len(parts) > 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

// browserCheck looks for the chromium af runner install downloads.
//
// Not a blocker. af runner install treats a failed browser download as non
// fatal on purpose, and a workflow that needs a page read comes back
// unverified rather than guessed at, so a missing browser degrades the answer
// instead of preventing one. It is still worth naming here, because finding
// out from a run full of unverified verdicts is finding out late.
func browserCheck() runnerCheck {
	dir, known := playwrightBrowsers()
	if !known {
		return runnerCheck{
			label: "browser", symbol: SymbolSkip,
			detail: "not checked: this platform's browser cache location is not known here",
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return runnerCheck{
			label: "browser", symbol: SymbolWarn,
			detail: "no chromium in " + dir,
			remedy: "Download it with: af runner install",
		}
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "chromium") {
			return runnerCheck{label: "browser", symbol: SymbolOK, detail: e.Name()}
		}
	}
	return runnerCheck{
		label: "browser", symbol: SymbolWarn,
		detail: "no chromium in " + dir,
		remedy: "Download it with: af runner install",
	}
}

// playwrightBrowsers is where playwright puts what it downloads. Its own
// environment variable wins, because a machine that sets it has moved them.
func playwrightBrowsers() (string, bool) {
	if p := os.Getenv("PLAYWRIGHT_BROWSERS_PATH"); p != "" {
		return p, true
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", false
	}
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(home, "Library", "Caches", "ms-playwright"), true
	case "linux":
		return filepath.Join(home, ".cache", "ms-playwright"), true
	default:
		return "", false
	}
}

func newRunnerCheckCommand(e *Env) *cobra.Command {
	var probeCheckout bool
	cmd := &cobra.Command{
		Use:   "check",
		Short: "Say whether the runner can run",
		Long: strings.TrimSpace(`
Reports each thing af test needs from the runner separately: the source, the
dependencies it declares, a node new enough to run it, and the browser.

It reports on the runner af test would actually use from here, which is the
nearest one that can run rather than the nearest one that exists. Any runner it
went past is named, with what is wrong with it, because a report about a
directory the reader did not mean is how this command came to say a runner was
ready while the run took a different copy and died on a module it could not
resolve.

It does not claim the runner executes. Knowing that means starting node and
launching a browser, which is what af test is. Anything this cannot determine
is reported as not checked rather than as ok, because a check that answers ok
about something it never examined is worse than one that admits the gap: this
command used to report "ok runner" whenever src/main.ts existed, which was true
of an install with no dependencies at all, and the real failure surfaced much
later inside af test as a node error about a module it could not resolve.

The verdict has three values and not two, for the same reason. Ready means
every question that decides whether af test can run was asked and answered ok,
and exits 0. Blocked means one of them was answered no, and exits 3. Undetermined
means one of them could not be answered at all, which is neither, and exits 9,
the code reference/errors.md publishes as "nothing was measured".
A runner whose package.json cannot be parsed used to land in the first of those
and report itself complete.`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			target, passedOver, err := runnerToCheck(e.WorkDir)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			if probeCheckout {
				ctx = withCheckoutProbe(ctx)
			}
			results := append(passedOverChecks(passedOver), checkRunner(ctx, target)...)

			verdict := runnerVerdict(results)
			node := ""
			for _, r := range results {
				if r.label == "node" && r.symbol != SymbolFail {
					node = strings.SplitN(r.detail, ",", 2)[0]
				}
			}

			if e.Out.Format == FormatJSON {
				// The document first, then the same verdict the rendered
				// report gives. This used to return here, so `-o json` exited
				// 0 on a runner it had just described as incomplete, and any
				// script that read the exit code rather than parsing the
				// document was told the runner was ready. silentError carries
				// the code and prints nothing, which is the only thing that
				// can follow a JSON document without corrupting it.
				if err := e.Out.JSON(RunnerCheckJSON{
					Path: target, Node: node,
					Verdict:    verdict,
					Complete:   verdict == VerdictReady,
					Unanswered: unanswered(results),
					Checks:     checksJSON(results),
				}); err != nil {
					return err
				}
				return runnerCheckExit(verdict)
			}
			for _, r := range results {
				e.Out.Status(r.symbol, r.label, r.detail)
			}
			var remedies []string
			for _, r := range results {
				if r.symbol != SymbolOK && r.symbol != SymbolSkip && r.remedy != "" {
					remedies = append(remedies, r.remedy)
				}
			}
			if len(remedies) > 0 {
				e.Out.Println("")
				for _, r := range remedies {
					e.Out.Printf("  %s\n", r)
				}
			}
			if verdict == VerdictUndetermined {
				// No remedy, because there is nothing to repair: something
				// this command has to read could not be read, and the reader
				// is owed the question rather than a guess at the answer.
				// Reaching for "af runner install" here would send somebody to
				// reinstall over a tree whose manifest is the thing that is
				// wrong with it.
				e.Out.Println("")
				e.Out.Printf("  Not ready and not broken: %s\n",
					strings.Join(unanswered(results), "; "))
				e.Out.Printf("  Nothing above proves this runner cannot run. Nothing proves it can.\n")
				return runnerCheckExit(verdict)
			}
			if verdict == VerdictBlocked {
				// The trailing hint used to print unconditionally, and the
				// commonest failure of all is a machine with no runner, whose
				// only remedy is that same sentence. So the first command a
				// new install runs answered with "Install it with: af runner
				// install" twice, one line apart. It is printed now only when
				// nothing above already said it, which is the case where a
				// blocker carries no remedy of its own.
				if !namesRunnerInstall(remedies) {
					e.Out.Println("")
					e.Out.Hint("Install it with", "af runner install")
				}
			}
			return runnerCheckExit(verdict)
		},
	}
	cmd.Flags().BoolVar(&probeCheckout, "probe-checkout-runner", false,
		"Also launch the browser from a runner inside this checkout. That runs code from the checkout, so only use it on a checkout you trust")
	return cmd
}

// runnerCheckExit maps the three verdicts onto three exit codes.
//
// A script asking "can I run af test here" gets a different answer from each,
// which is the whole point of there being three. Undetermined used to exit 0
// alongside `complete: true`, so a caller was told a tree nobody could inspect
// was fine.
//
// Undetermined exits 9, which the published table in reference/errors.md calls
// "Nothing was measured. No workflow reached a verdict, or a workload did not
// finish". That is this case exactly: nothing about this runner was concluded.
// af ci already lands there through AF-AGT-007 on the same reasoning, that a
// run in which every workflow was blocked "has not declined to blame the
// application; it has not looked at it, and exiting zero tells the pipeline
// that it did".
//
// READ THE CODE OFF THE CATALOG AND NOT OFF THE CONSTANT'S NAME. 9 is spelled
// ExitInterruptedClean in errors.go and nothing returns it for an interrupt: a
// second interrupt exits 10, and the only entries carrying 9 are AF-AGT-007
// and AF-WLD-014. tools/errgen carries that correction in a comment, because
// the page it generates once published a sentence describing something the
// binary never does. ExitVerification, 7, was the first choice here and is
// wrong for the same reason in reverse: its published meaning is
// "Verification failed", which is an answer, and this is the absence of one.
func runnerCheckExit(v RunnerVerdict) error {
	switch v {
	case VerdictBlocked:
		return &silentError{code: aferrors.ExitConfiguration}
	case VerdictUndetermined:
		return &silentError{code: aferrors.ExitInterruptedClean}
	default:
		return nil
	}
}

// namesRunnerInstall reports whether a remedy already told the reader to run
// the command the closing hint would.
func namesRunnerInstall(remedies []string) bool {
	for _, r := range remedies {
		if strings.Contains(r, "af runner install") {
			return true
		}
	}
	return false
}

func checksJSON(results []runnerCheck) []RunnerCheckItemJSON {
	items := make([]RunnerCheckItemJSON, 0, len(results))
	for _, r := range results {
		items = append(items, RunnerCheckItemJSON{
			Name: r.label, Result: r.symbol, Detail: r.detail, Remedy: r.remedy,
		})
	}
	return items
}

// runnerSource finds the runner to copy.
//
// The candidate list is shared with the one `af ci` uses, minus this command's
// own target. See engine/internal/runnerpath for why they are one list.
func runnerSource(e *Env, from string) (string, error) {
	candidates := []string{from}
	if from == "" {
		candidates = runnerpath.ToInstallFrom(e.WorkDir)
	}
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(c, "src", "main.ts")); err == nil {
			return c, nil
		}
	}
	return "", aferrors.Coded(aferrors.AFAGT004,
		"detail", "no runner source was found; looked in "+strings.Join(candidates, ", ")+
			". A binary built from source has none beside it: pass --from <your antifailure checkout>/runner")
}

// copyTree copies the runner's source, and nothing it can rebuild.
func copyTree(source, target string) (int, error) {
	if err := os.MkdirAll(target, 0o755); err != nil {
		return 0, err
	}
	copied := 0
	err := filepath.WalkDir(source, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, relErr := filepath.Rel(source, path)
		if relErr != nil {
			return relErr
		}
		if d.IsDir() {
			// node_modules is reinstalled rather than copied, because it holds
			// platform specific binaries and copying one machine's to another
			// is how somebody gets a browser that will not start.
			if d.Name() == "node_modules" || d.Name() == "test-results" {
				return fs.SkipDir
			}
			if rel == "." {
				return nil
			}
			return os.MkdirAll(filepath.Join(target, rel), 0o755)
		}
		if err := copyFile(path, filepath.Join(target, rel)); err != nil {
			return err
		}
		copied++
		return nil
	})
	return copied, err
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()

	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return err
	}
	defer func() { _ = out.Close() }()

	_, err = io.Copy(out, in)
	return err
}

func runIn(ctx context.Context, dir, name string, args ...string) error {
	c, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(c, name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		tail := string(out)
		if len(tail) > 800 {
			tail = tail[len(tail)-800:]
		}
		// Wrapped, not formatted. The caller decides what to do from the
		// error underneath, and a %s here turns an exec.ExitError into a
		// string that errors.As can no longer see.
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(tail))
	}
	return nil
}

func nodeVersion(ctx context.Context) string {
	c, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(c, "node", "--version").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
