package check

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// A test suite says which test broke somewhere in the middle of what it prints,
// and ends with a stack trace, a dump of both values or the packages that
// passed. The last lines of the output therefore often name nothing. This file
// reads the output of the common test runners for two facts: which tests
// failed and why, and whether any test ran at all.
//
// It never decides that a check failed. The exit status does that. It can say
// that a check had no answer to give, see ranNoTests and blamesDocker. A runner
// it does not know gives an empty answer, and the reader sees the end of the
// output, as before.

const (
	// failuresMaxBytes is less than the 2000 characters the pull request
	// comment keeps, so the line that counts the rest is never cut off.
	failuresMaxBytes = 1800
	// failureMessageLines is the most that is kept of one test's message. When
	// many tests fail, less is kept, so that every name still fits.
	failureMessageLines = 12
)

// failureMark recognises the line a test runner prints for a failing test.
type failureMark struct {
	line *regexp.Regexp
	// flat is set when the runner writes the message at the margin. Otherwise
	// the message is whatever is indented deeper than the marked line.
	flat bool
	// tap is set when the message is the error field of a YAML block.
	tap bool
	// golang is set for a Go test, whose panic is written at the margin.
	golang bool
}

// Each pattern captures the name. They are strict because other tools print
// similar lines: ESLint ends with "✖ 3 problems", and Jest puts "● Console"
// above a log line.
var failureMarks = []failureMark{
	// Node's spec reporter: ✖ name (1.23ms)
	{line: regexp.MustCompile(`^\s*✖ (.+) \([\d.]+ms\)$`)},
	// TAP, which Node 22 and older print when the output is not a terminal.
	{line: regexp.MustCompile(`^\s*not ok \d+ - (.+)$`), tap: true},
	// Go: --- FAIL: TestName (0.00s)
	{line: regexp.MustCompile(`^\s*--- FAIL: (.+) \([\d.]+s\)$`), golang: true},
	// Go, a test still running when the time was up.
	{line: regexp.MustCompile(`^\t\t((?:Test|Fuzz|Example)\S*) \([\dhms.]+\)$`)},
	// Go, a package that did not compile.
	{line: regexp.MustCompile(`^FAIL\s+(\S+ \[(?:build|setup) failed\])$`)},
	// Jest: "  ● suite › name"
	{line: regexp.MustCompile(`^  ● (.+)$`)},
	// Vitest: " FAIL  file.test.ts > name"
	{line: regexp.MustCompile(`^ ?FAIL  (.+ > .+)$`), flat: true},
	// pytest's summary: FAILED path::name - message
	{line: regexp.MustCompile(`^FAILED (\S+::.+)$`)},
	// Cargo: ---- module::name stdout ----
	{line: regexp.MustCompile(`^---- (.+) stdout ----$`), flat: true},
}

var (
	// Every control sequence and every other control character that prints
	// nothing, not only colours: any of them can stand inside a value.
	ansiColour = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[@-Z\\-_]|[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]`)
	stackFrame = regexp.MustCompile(`^\s*(?:at |❯ )`)
	tapField   = regexp.MustCompile(`^\s*(?:code|name|stack|expected|actual|operator):`)
	tapParent  = regexp.MustCompile(`^\d+ subtests? failed$`)
	tapEscape  = regexp.MustCompile(`\\([\\#])`)
	notKept    = regexp.MustCompile(`(?m)^\[\.\.\. \d+ bytes not kept \.\.\.\]$`)
	testNamed  = regexp.MustCompile(`(?i)\b(?:tests?|specs?|jest|vitest|pytest|mocha)\b`)
	tapSkipped = regexp.MustCompile(`(?i) # (?:skip|todo)\b`)
)

// plain is text without what a terminal reads and a person does not see.
func plain(s string) string { return ansiColour.ReplaceAllString(s, "") }

type failure struct {
	name    string
	message []string
}

// failuresIn is the failing tests that output names, each with the start of its
// message, or empty when it names none. The text must already be redacted.
func failuresIn(output string) string {
	lines := strings.Split(plain(output), "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " \t\r")
	}
	var found []failure
	at := map[string]int{}
	for i, line := range lines {
		mark, name := markOf(line)
		if name == "" {
			continue
		}
		f := failure{name: name, message: messageAfter(lines[i+1:], line, mark)}
		// Node prints a failing test twice, in the tree without its message and
		// at the end with it.
		if j, seen := at[name]; seen {
			if len(found[j].message) == 0 {
				found[j] = f
			}
			continue
		}
		at[name] = len(found)
		found = append(found, f)
	}
	text := renderFailures(found)
	if text != "" && notKept.MatchString(output) {
		text += "\nThe output was too long to keep whole, so more tests may have failed."
	}
	return text
}

// looksLikeTests says whether a check is a test suite, from its own name and
// command. A suite that fails and names no test was stopped before it could, and
// the report says so. A linter that fails names no test either, and that is no
// news.
func looksLikeTests(s Spec) bool {
	return testNamed.MatchString(s.Name + " " + displayCommand(s.Command, s.Args))
}

func markOf(line string) (failureMark, string) {
	for _, m := range failureMarks {
		sub := m.line.FindStringSubmatch(line)
		if sub == nil || sub[1] == "Console" || (m.tap && tapSkipped.MatchString(line)) {
			continue
		}
		if m.tap {
			return m, tapEscape.ReplaceAllString(sub[1], "$1")
		}
		return m, sub[1]
	}
	return failureMark{}, ""
}

// messageAfter is the message under a marked line, without the stack trace.
func messageAfter(rest []string, marked string, mark failureMark) []string {
	var out []string
	inError := false
	for _, line := range rest {
		if _, name := markOf(line); name != "" || stackFrame.MatchString(line) || len(out) == failureMessageLines {
			break
		}
		text := strings.TrimSpace(line)
		switch {
		case mark.tap:
			if text == "..." || (inError && tapField.MatchString(line)) {
				return out
			}
			if value, ok := strings.CutPrefix(text, "error:"); ok {
				inError = true
				if value = strings.Trim(strings.TrimSpace(value), `'"`); value != "" && value != "|-" && !tapParent.MatchString(value) {
					out = append(out, value)
				}
			} else if inError && text != "" {
				out = append(out, text)
			}
		case text == "":
			if mark.flat && len(out) > 0 {
				return out
			}
		case mark.golang && strings.HasPrefix(line, "panic: "):
			return append(out, line)
		case !mark.flat && indentOf(line) <= indentOf(marked):
			return out
		default:
			out = append(out, line)
		}
	}
	return out
}

func indentOf(line string) int { return len(line) - len(strings.TrimLeft(line, " \t")) }

// renderFailures writes the tests that have a message first, because a suite
// that failed only since a test inside it failed has none. The names matter most,
// so messages are shortened until every name fits. When the names alone do not
// fit, the last line says how many are left out.
func renderFailures(found []failure) string {
	ordered := make([]failure, 0, len(found))
	for _, withMessage := range []bool{true, false} {
		for _, f := range found {
			if (len(f.message) > 0) == withMessage {
				ordered = append(ordered, f)
			}
		}
	}
	var text string
	left := 0
	for _, lines := range []int{failureMessageLines, 6, 3, 1, 0} {
		if text, left = writeFailures(ordered, lines); left == 0 {
			break
		}
	}
	if left > 0 {
		text += fmt.Sprintf("%d more failing tests are not shown\n", left)
	}
	return strings.TrimRight(text, "\n")
}

// writeFailures writes as many tests as fit, each with at most the given number
// of message lines, and returns how many did not fit.
func writeFailures(found []failure, lines int) (text string, left int) {
	var b strings.Builder
	for i, f := range found {
		entry := "FAILED " + f.name + "\n"
		for _, m := range f.message[:min(lines, len(f.message))] {
			entry += "  " + strings.TrimSpace(m) + "\n"
		}
		room := failuresMaxBytes - b.Len()
		if len(entry) > room && len(found) == 1 {
			entry = strings.ToValidUTF8(entry[:room-1], "") + "\n"
		}
		if len(entry) > room {
			return b.String(), len(found) - i
		}
		b.WriteString(entry)
	}
	return b.String(), 0
}

var (
	nodeCount = regexp.MustCompile(`(?m)^[#ℹ] (tests|skipped) (\d+)$`)
	// Node counts a file that defines no test as one test that passed, under
	// the file's own name.
	nodeFile    = regexp.MustCompile(`(?m)^(?:✔|ok \d+ -) \S+\.[cm]?[jt]sx?(?: \([\d.]+ms\))?$`)
	cargoCount  = regexp.MustCompile(`(?m)^test result: ok\. (\d+) passed`)
	goPackage   = regexp.MustCompile(`(?m)^(?:ok  |\?   )\t\S+\t.*$`)
	goNoTests   = regexp.MustCompile(`\[no test(?:s to run| files)\]`)
	pytestCount = regexp.MustCompile(`(?m)^(?:=+ )?((?:\d+ [a-z]+, )*\d+ [a-z]+) in [\d.]+s\b`)
	pytestRan   = regexp.MustCompile(`\d+ (?:passed|failed|xfailed|xpassed|errors?)\b`)
	emptyPhrase = regexp.MustCompile(`(?m)^No test(?:s| files) found, exiting with code 0$`)
)

// ranNoTests reports that a test runner's own summary says it ran nothing. Such
// a run exits zero, so a renamed folder or a filter that matches nothing would
// otherwise read as a suite that passed. One output can hold several summaries,
// one for each package, and it is empty only when all of them are.
func ranNoTests(output string) bool {
	text := plain(output)
	summaries, ran := 0, 0
	for _, m := range nodeCount.FindAllStringSubmatch(text, -1) {
		n, _ := strconv.Atoi(m[2])
		if m[1] == "tests" {
			summaries++
			ran += n
		} else {
			ran -= n
		}
	}
	if summaries > 0 {
		ran -= len(nodeFile.FindAllString(text, -1))
	}
	for _, m := range cargoCount.FindAllStringSubmatch(text, -1) {
		n, _ := strconv.Atoi(m[1])
		summaries++
		ran += n
	}
	for _, line := range goPackage.FindAllString(text, -1) {
		summaries++
		if !goNoTests.MatchString(line) {
			ran++
		}
	}
	for _, m := range pytestCount.FindAllStringSubmatch(text, -1) {
		summaries++
		if pytestRan.MatchString(m[1]) {
			ran++
		}
	}
	summaries += len(emptyPhrase.FindAllString(text, -1))
	return summaries > 0 && ran <= 0
}

// noDocker is how the docker command and af begin the message that nothing
// answered, in small letters.
var noDocker = []string{
	"failed to connect to the docker api at",
	"cannot connect to the docker daemon",
	"permission denied while trying to connect to the docker",
	"docker could not be reached at",
}

// afterDocker is what docker, af and the tools that start a command still print
// once it has said that Docker did not answer. It names no other reason to stop.
var afterDocker = regexp.MustCompile(`^(?:npm (?:error|err!)(?: |$)|(?:next|more|cause): |` +
	`\S*make(?:\[\d+\])?: \*\*\* |error command failed with exit code \d+\.$|info visit https://yarnpkg\.com/|` +
	`\[?elifecycle\]?\s|(?:see|run) 'docker |errors pretty printing info$)`)

// blamesDocker reports that the last thing a command says, before it ends with a
// status other than zero, is that Docker did not answer, and that it names no
// failing test. A suite that names one did run. A command that says anything after
// the message went on without Docker, and stopped for another reason.
//
// These are the command's own words. It can print them for any reason, and a
// change can break the address its check looks for Docker at. So they excuse
// nothing by themselves: they are only when it is worth asking Docker, see
// Runner.DockerDown.
func blamesDocker(status int, output string) bool {
	if status == 0 || failuresIn(output) != "" {
		return false
	}
	said := unfolded(strings.ToLower(OutputTail(plain(output), OutputTailLines)))
	for _, line := range slices.Backward(said) {
		if line != "" && !afterDocker.MatchString(line) {
			return slices.ContainsFunc(noDocker, func(words string) bool { return strings.Contains(line, words) })
		}
	}
	return false
}

// unfolded is the lines of text with single spaces, and with a message that af
// folded to the width of a terminal on one line again. af puts the rest of a
// message under its second word. A line at any other depth is a line of its own.
func unfolded(text string) []string {
	var out []string
	under := -1
	for line := range strings.Lines(text) {
		line = strings.TrimRight(line, " \t\r\n")
		words := strings.Join(strings.Fields(line), " ")
		if words != "" && indentOf(line) == under {
			out[len(out)-1] += " " + words
			continue
		}
		out = append(out, words)
		under = -1
		if first, _, more := strings.Cut(words, " "); more {
			under = indentOf(line) + len(first) + 1
		}
	}
	return out
}
