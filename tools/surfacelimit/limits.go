package main

import (
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	limitsPath = "tools/docs/surface-limits.tsv"
	approver   = "Vir"
)

// kind is one thing that is counted, and what to do when there is one more.
type kind struct {
	key  string
	name string
	fold string
}

var kinds = []kind{
	{"top-level-commands", "top level commands",
		"Run the new capability inside `af test`, where everybody gets it, and remove the command."},
	{"default-agent-tools", "default agent tools",
		"Run the new capability inside `af test` and `check_change`, or offer the tool only when an agent asks for it."},
	{"clients-given-every-tool", "clients given every tool at first",
		"Give the client the short list that the others get."},
	{"required-settings", "required settings",
		"Give the setting a default that works, so that nobody has to write it."},
	{"manifest-blocks", "top level manifest blocks",
		"Make the capability work inside `af test` with no setting, or put the setting in a block that exists."},
}

// limit is one row of the limit file.
type limit struct {
	max      int
	date     string
	approved string
	reason   string
	line     int
}

func parseLimits(body string) (map[string]limit, error) {
	known := map[string]bool{}
	for _, k := range kinds {
		known[k.key] = true
	}
	out := map[string]limit{}
	for i, text := range strings.Split(body, "\n") {
		at := fmt.Sprintf("%s:%d", limitsPath, i+1)
		if strings.TrimSpace(text) == "" || strings.HasPrefix(text, "#") {
			continue
		}
		f := strings.Split(text, "\t")
		if len(f) != 5 {
			return nil, fmt.Errorf("%s has %d fields separated by tabs and needs 5", at, len(f))
		}
		for j := range f {
			f[j] = strings.TrimSpace(f[j])
		}
		if !known[f[0]] {
			return nil, fmt.Errorf("%s limits %q, which this check does not count", at, f[0])
		}
		if _, twice := out[f[0]]; twice {
			return nil, fmt.Errorf("%s limits %s a second time", at, f[0])
		}
		n, err := strconv.Atoi(f[1])
		if err != nil || n < 0 {
			return nil, fmt.Errorf("%s has the limit %q, which is not a count", at, f[1])
		}
		if _, err := time.Parse(time.DateOnly, f[2]); err != nil {
			return nil, fmt.Errorf("%s has the date %q and needs one like 2026-12-22", at, f[2])
		}
		if f[3] != approver {
			return nil, fmt.Errorf("%s is approved by %q, and only %s sets a limit", at, f[3], approver)
		}
		if len(f[4]) < 20 {
			return nil, fmt.Errorf("%s gives the reason %q, which is too short to be one", at, f[4])
		}
		out[f[0]] = limit{max: n, date: f[2], approved: f[3], reason: f[4], line: i + 1}
	}
	for _, k := range kinds {
		if _, ok := out[k.key]; !ok {
			return nil, fmt.Errorf("%s has no limit for %s", limitsPath, k.key)
		}
	}
	return out, nil
}

// raise is one limit that is higher than it was on the base branch.
type raise struct {
	text string
	line int
}

// raises finds every limit this change put up. One without a new date and a
// new reason is refused, because its old approval was for the old number.
func raises(before, now map[string]limit) (raised []raise, refused []string) {
	for _, k := range kinds {
		was, had := before[k.key]
		is := now[k.key]
		if !had || is.max <= was.max {
			continue
		}
		raised = append(raised, raise{line: is.line, text: fmt.Sprintf(
			"This change raises the limit on %s from %d to %d. It says %s approved that on %s: %s "+
				"Only %s may allow this. If %s did not, do not merge it.",
			k.name, was.max, is.max, is.approved, is.date, is.reason, approver, approver)})
		if is.reason == was.reason || is.date < was.date {
			refused = append(refused, fmt.Sprintf(
				"the limit on %s went from %d to %d with the approval of the old limit. "+
					"Ask %s, then write the date and the reason of the answer at %s:%d.",
				k.name, was.max, is.max, approver, limitsPath, is.line))
		}
	}
	return raised, refused
}

// compare holds each count to its limit.
func compare(limits map[string]limit, counts map[string][]string, before baseTree) []string {
	var out []string
	for _, k := range kinds {
		names, l := counts[k.key], limits[k.key]
		switch {
		case len(names) > l.max:
			which := "All of them: " + strings.Join(names, ", ")
			if added := before.missing(k.key, names); len(added) > 0 {
				which = "Not in the schema or on the reference page of the base branch: " + strings.Join(added, ", ")
			}
			out = append(out, fmt.Sprintf(
				"there are %d %s and the limit is %d.\n  %s.\n  %s\n"+
					"  If it cannot be done that way, ask %s. Only %s may raise the limit in %s. "+
					"Do not raise it yourself.",
				len(names), k.name, l.max, which, k.fold, approver, approver, limitsPath))
		case len(names) < l.max:
			out = append(out, fmt.Sprintf(
				"there are %d %s and the limit is %d.\n  Lower the limit to %d at %s:%d in this change, "+
					"so that the room is not kept. Lowering it needs no approval.",
				len(names), k.name, l.max, len(names), limitsPath, l.line))
		}
	}
	return out
}

// baseTree is what the base branch had. The limits decide whether one was
// raised. The rest only helps a failure name what is new.
type baseTree struct {
	limits map[string]limit
	names  map[string]map[string]bool
	pages  map[string]string
}

// readBase reads the commit this change started from. On the base branch
// itself that is the commit before.
func readBase(root, ref string) (baseTree, error) {
	out := baseTree{names: map[string]map[string]bool{}, pages: map[string]string{}}
	at, err := git(root, "merge-base", ref, "HEAD")
	if err != nil {
		return out, fmt.Errorf("finding where this change left %s, to see whether a limit was raised: %w", ref, err)
	}
	head, err := git(root, "rev-parse", "HEAD")
	if err != nil {
		return out, err
	}
	if at == head {
		if at, err = git(root, "rev-parse", "HEAD^1"); err != nil {
			return out, fmt.Errorf("reading the commit before this one, to see whether a limit was raised: %w", err)
		}
	}
	show := func(path string) (string, bool, error) {
		listed, err := git(root, "ls-tree", "--name-only", at, "--", path)
		if err != nil || listed == "" {
			return "", false, err
		}
		body, err := git(root, "show", at+":"+path)
		return body, true, err
	}

	body, there, err := show(limitsPath)
	if err != nil {
		return out, err
	}
	if there {
		if out.limits, err = parseLimits(body); err != nil {
			return out, fmt.Errorf("the limits on the base branch: %w", err)
		}
	}
	if body, there, _ = show(schemaPath); there {
		if blocks, required, err := readSchema([]byte(body)); err == nil {
			out.names["manifest-blocks"] = setOf(blocks)
			out.names["required-settings"] = setOf(required)
		}
	}
	out.pages["top-level-commands"], _, _ = show("docs/src/content/docs/reference/cli.md")
	out.pages["default-agent-tools"], _, _ = show("docs/src/content/docs/reference/mcp.md")
	return out, nil
}

// missing names what was not found on the base branch. Settings are looked up
// in its schema. Commands and tools are looked up on its reference pages, so
// one that was never documented is named as well. It is empty when nothing can
// be told, and the failure then prints every name.
func (b baseTree) missing(key string, names []string) []string {
	var out []string
	for _, n := range names {
		if had := b.names[key]; had != nil {
			if !had[n] {
				out = append(out, n)
			}
			continue
		}
		word := n
		if key == "top-level-commands" {
			word = "af " + n
		}
		if page := b.pages[key]; page != "" &&
			!regexp.MustCompile(`\b`+regexp.QuoteMeta(word)+`\b`).MatchString(page) {
			out = append(out, n)
		}
	}
	return out
}

func setOf(names []string) map[string]bool {
	out := map[string]bool{}
	for _, n := range names {
		out[n] = true
	}
	return out
}

func git(root string, args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", root}, args...)...).Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(string(exit.Stderr)))
		}
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	return strings.TrimSpace(string(out)), nil
}
