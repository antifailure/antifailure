package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	mapFile     = "AGENTS.md"
	tasksFile   = "TASKS.md"
	mapMaxLines = 150
)

// localNotes are files a person may keep beside AGENTS.md without committing
// them. AGENTS.md names them, and the repository must never track them: git
// replaces an ignored file on checkout without asking, so a tracked copy would
// destroy the notes of whoever has them.
var localNotes = []string{"CLAUDE.md", "PROGRESS.md"}

var (
	codeSpan     = regexp.MustCompile("`([^`]+)`")
	markdownLink = regexp.MustCompile(`\]\(([^)\s]+)\)`)
	pathToken    = regexp.MustCompile(`^[A-Za-z0-9_.()*/-]+$`)
	symbolToken  = regexp.MustCompile(`^([A-Za-z0-9_./-]+\.[a-z]+):([A-Za-z_][A-Za-z0-9_]*)$`)
	envToken     = regexp.MustCompile(`^[A-Z][A-Z0-9]*(_[A-Z0-9]+)+$`)
	envPrefix    = regexp.MustCompile(`^([A-Z][A-Z0-9_]*)=\S+$`)
	testFunc     = regexp.MustCompile(`(?m)^func Test\w+\(`)
	mainClause   = regexp.MustCompile(`(?m)^package main$`)
)

// checker holds what the repository has, so that a claim is compared with what
// git tracks and not with what happens to be on this disk.
type checker struct {
	root    string
	tracked map[string]bool
}

func newChecker(root string) (*checker, error) {
	out, err := exec.Command("git", "-C", root, "ls-files", "-z").Output()
	if err != nil {
		return nil, fmt.Errorf("asking git what %s tracks: %w", root, err)
	}
	c := &checker{root: root, tracked: map[string]bool{}}
	for _, file := range strings.Split(string(out), "\x00") {
		for p := file; p != "" && p != "." && p != "/"; p = path.Dir(p) {
			c.tracked[p] = true
		}
	}
	if len(c.tracked) == 0 {
		return nil, fmt.Errorf("git tracks nothing under %s, so nothing could be checked", root)
	}
	return c, nil
}

// checkMap reads a repository guide and returns everything in it that is not true, and
// how many claims it looked at. Code in backticks that it cannot classify is a
// problem too, so nothing in the file goes unchecked without a word.
func (c *checker) checkMap(file, body string) (problems []string, checked int) {
	lines := strings.Split(strings.TrimSuffix(body, "\n"), "\n")
	report := func(line int, format string, args ...any) {
		problems = append(problems, fmt.Sprintf("%s:%d: %s", file, line, fmt.Sprintf(format, args...)))
	}

	if len(lines) > mapMaxLines {
		report(len(lines), "the file has %d lines and the limit is %d", len(lines), mapMaxLines)
	}
	if file == mapFile {
		for _, note := range localNotes {
			if !strings.Contains(lines[0], "`"+note+"`") {
				report(1, "the first line has to send the reader to %s when it is there", note)
			}
			if c.tracked[note] {
				report(1, "%s is tracked, and a checkout would overwrite the copy somebody keeps untracked", note)
			}
		}
	}
	fenced := false
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fenced = !fenced
			continue
		}
		if fenced {
			if command := strings.TrimSpace(line); command != "" && !strings.HasPrefix(command, "#") {
				checked++
				if err := c.command(command); err != nil {
					report(i+1, "`%s`: %v", command, err)
				}
			}
			continue
		}
		for _, m := range codeSpan.FindAllStringSubmatch(line, -1) {
			checked++
			if err := c.span(m[1]); err != nil {
				report(i+1, "`%s`: %v", m[1], err)
			}
		}
		for _, m := range markdownLink.FindAllStringSubmatch(line, -1) {
			checked++
			if err := c.path(m[1]); err != nil {
				report(i+1, "link to %s: %v", m[1], err)
			}
		}
		if strings.Count(line, "`")%2 != 0 {
			report(i+1, "a backtick is not closed on this line, so what it opens was not checked")
		}
	}
	if fenced {
		report(len(lines), "a code block is not closed")
	}
	return problems, checked
}

// span checks one piece of inline code.
func (c *checker) span(token string) error {
	for _, note := range localNotes {
		if token == note {
			return nil
		}
	}
	if m := symbolToken.FindStringSubmatch(token); m != nil {
		return c.symbol(m[1], m[2])
	}
	if envToken.MatchString(token) {
		return c.envVar(token)
	}
	if token == "af" {
		return c.path("engine/cmd/af")
	}
	if strings.HasPrefix(token, "af ") {
		return c.afCommand(token)
	}
	if strings.Contains(token, " ") {
		return c.command(token)
	}
	if pathToken.MatchString(token) {
		return c.path(token)
	}
	return fmt.Errorf("this is not a path, a symbol in a file, a variable or a command, so nothing can check it")
}

// path accepts a tracked file or directory, or a pattern that matches one.
func (c *checker) path(p string) error {
	p = strings.TrimSuffix(p, "/")
	if c.tracked[p] {
		return nil
	}
	if strings.Contains(p, "*") {
		for have := range c.tracked {
			if ok, _ := path.Match(p, have); ok {
				return nil
			}
		}
		return fmt.Errorf("the pattern matches nothing git tracks")
	}
	return fmt.Errorf("git tracks no such path")
}

func (c *checker) symbol(file, name string) error {
	if err := c.path(file); err != nil {
		return err
	}
	body, err := os.ReadFile(filepath.Join(c.root, file))
	if err != nil {
		return err
	}
	if !regexp.MustCompile(`\b` + name + `\b`).Match(body) {
		return fmt.Errorf("%s does not contain %s", file, name)
	}
	return nil
}

// envVar requires something other than a document to mention the variable.
func (c *checker) envVar(name string) error {
	err := exec.Command("git", "-C", c.root, "grep", "-q", "-w", "-F", name,
		"--", "*.go", "*.ts", "*.mjs", "*.sh", "justfile").Run()
	if err != nil {
		return fmt.Errorf("no code reads the variable %s", name)
	}
	return nil
}

// afCommand looks a command up in the generated reference, which has a heading
// for each one.
func (c *checker) afCommand(name string) error {
	const reference = "docs/src/content/docs/reference/cli.md"
	body, err := os.ReadFile(filepath.Join(c.root, reference))
	if err != nil {
		return err
	}
	if !regexp.MustCompile("(?m)^#+ `?" + regexp.QuoteMeta(name) + "`?$").Match(body) {
		return fmt.Errorf("%s has no heading for this command", reference)
	}
	return nil
}

// command checks a shell line. It reads the few shapes AGENTS.md uses and
// refuses any other, so a new shape needs a rule here first.
func (c *checker) command(line string) error {
	dir := "."
	for _, part := range strings.Split(line, " && ") {
		words, err := splitWords(part)
		if err != nil {
			return err
		}
		for len(words) > 0 {
			m := envPrefix.FindStringSubmatch(words[0])
			if m == nil {
				break
			}
			if err := c.envVar(m[1]); err != nil {
				return err
			}
			words = words[1:]
		}
		if len(words) < 2 {
			return fmt.Errorf("%q is not a command this check can read", part)
		}
		switch words[0] {
		case "cd":
			dir = path.Join(dir, words[1])
			err = c.path(dir)
		case "just":
			err = c.recipe(words[1])
		case "go":
			err = c.goCommand(dir, words[1:])
		case "npm":
			err = c.npm(dir, words[1:])
		case "node":
			err = c.node(dir, words[1:])
		default:
			err = fmt.Errorf("no rule here checks a command that starts with %q", words[0])
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (c *checker) recipe(name string) error {
	body, err := os.ReadFile(filepath.Join(c.root, "justfile"))
	if err != nil {
		return err
	}
	if !regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(name) + `( [^:=\n]*)?:([^=]|$)`).Match(body) {
		return fmt.Errorf("the justfile has no recipe called %s", name)
	}
	return nil
}

func (c *checker) goCommand(dir string, words []string) error {
	// Packages come first and flags after them, which is how AGENTS.md writes
	// both commands.
	var pkgs []string
	args := words[1:]
	for len(args) > 0 && strings.HasPrefix(args[0], "./") {
		pkgs = append(pkgs, path.Join(dir, args[0]))
		args = args[1:]
	}
	if len(pkgs) == 0 {
		return fmt.Errorf("a go command needs a package that starts with ./")
	}
	for _, pkg := range pkgs {
		if err := c.path(pkg); err != nil {
			return fmt.Errorf("%s: %w", pkg, err)
		}
	}
	switch words[0] {
	case "run":
		return c.goRun(dir, pkgs[0], args)
	case "test":
		return c.goTest(pkgs, args)
	}
	return fmt.Errorf("no rule here checks `go %s`", words[0])
}

func (c *checker) goRun(dir, pkg string, args []string) error {
	if !c.sourceHas(pkg, "*.go", mainClause) {
		return fmt.Errorf("%s is not a program", pkg)
	}
	for _, arg := range args {
		if flag, ok := strings.CutPrefix(arg, "-"); ok {
			if !c.sourceHas(pkg, "*.go", flagNamed(flag)) {
				return fmt.Errorf("%s has no flag -%s", pkg, flag)
			}
		} else if arg != "." {
			if err := c.path(path.Join(dir, arg)); err != nil {
				return fmt.Errorf("%s: %w", arg, err)
			}
		}
	}
	return nil
}

func (c *checker) goTest(pkgs, args []string) error {
	for _, pkg := range pkgs {
		if !c.sourceHas(pkg, "*_test.go", testFunc) {
			return fmt.Errorf("%s has no test", pkg)
		}
	}
	anyHas := func(re *regexp.Regexp) bool {
		for _, pkg := range pkgs {
			if c.sourceHas(pkg, "*_test.go", re) {
				return true
			}
		}
		return false
	}
	for i := 0; i < len(args); i++ {
		name, ok := strings.CutPrefix(args[i], "-")
		switch {
		case !ok:
			return fmt.Errorf("%q is not a flag", args[i])
		case name == "run":
			if i++; i == len(args) {
				return fmt.Errorf("-run has no pattern")
			}
			// Each alternative on its own: one that matches nothing would hide
			// behind the others, and go test passes when nothing matches.
			for _, pattern := range strings.Split(args[i], "|") {
				re, err := regexp.Compile(`(?m)^func Test\w*` + strings.TrimPrefix(pattern, "Test"))
				if err != nil {
					return err
				}
				if !anyHas(re) {
					return fmt.Errorf("no test matches -run %s", pattern)
				}
			}
		case !anyHas(flagNamed(name)):
			return fmt.Errorf("no test there declares the flag -%s", name)
		}
	}
	return nil
}

func flagNamed(name string) *regexp.Regexp {
	return regexp.MustCompile(`flag\.\w+\((&\w+, )?"` + regexp.QuoteMeta(name) + `"`)
}

func (c *checker) sourceHas(pkg, files string, re *regexp.Regexp) bool {
	names, _ := filepath.Glob(filepath.Join(c.root, pkg, files))
	for _, name := range names {
		if body, err := os.ReadFile(name); err == nil && re.Match(body) {
			return true
		}
	}
	return false
}

// npm checks `npm --prefix DIR test` and `npm --prefix DIR run SCRIPT`, each
// with an optional `--workspace DIR`.
func (c *checker) npm(dir string, words []string) error {
	script := ""
	for i := 0; i < len(words); i++ {
		switch words[i] {
		case "--prefix", "--workspace", "run":
			if i+1 == len(words) {
				return fmt.Errorf("%s has no value", words[i])
			}
			if words[i] == "run" {
				script = words[i+1]
			} else {
				dir = path.Join(dir, words[i+1])
			}
			i++
		case "test":
			script = "test"
		default:
			return fmt.Errorf("no rule here checks the npm argument %q", words[i])
		}
	}
	if script == "" {
		return fmt.Errorf("the npm command runs no script")
	}
	manifest := path.Join(dir, "package.json")
	if err := c.path(manifest); err != nil {
		return fmt.Errorf("%s: %w", manifest, err)
	}
	body, err := os.ReadFile(filepath.Join(c.root, manifest))
	if err != nil {
		return err
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if err := json.Unmarshal(body, &pkg); err != nil {
		return fmt.Errorf("%s: %w", manifest, err)
	}
	if _, ok := pkg.Scripts[script]; !ok {
		return fmt.Errorf("%s has no script called %s", manifest, script)
	}
	return nil
}

// node checks `node --test FILE...`.
func (c *checker) node(dir string, words []string) error {
	if words[0] != "--test" || len(words) == 1 {
		return fmt.Errorf("only `node --test FILE` can be checked")
	}
	for _, file := range words[1:] {
		if err := c.path(path.Join(dir, file)); err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
	}
	return nil
}

// splitWords splits on spaces and keeps a single quoted argument whole.
func splitWords(line string) ([]string, error) {
	var words []string
	for i, part := range strings.Split(line, "'") {
		if i%2 == 1 {
			words = append(words, part)
		} else {
			words = append(words, strings.Fields(part)...)
		}
	}
	if strings.Count(line, "'")%2 != 0 {
		return nil, fmt.Errorf("a quote is not closed")
	}
	return words, nil
}
