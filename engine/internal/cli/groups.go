package cli

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

// The groups the help is printed in, and the one line some commands carry about
// how they relate to af setup and af test.
//
// af used to print every command in one alphabetical list: 48 of them, so
// change, chaos and ci came first and setup, test and up were near the bottom.
// Nothing in it said which five a person needs. Each capability arrives as its
// own command, so that list only grows.
//
// The table is here, in one place, for the reason commandExamples is: a group
// chosen beside each command is a group nobody can read for sense, and a new
// command with no entry has to fail a test.
// TestEveryCommandHasAGroup holds both directions.

// commandGroup is one heading of the help and the commands under it, in the
// order they are printed.
type commandGroup struct {
	id       string
	title    string
	commands []string
}

// everydayGroup is the group the first screen prints in full. Keep it short:
// everything else is one word on that screen.
const everydayGroup = "everyday"

// contributedGroup holds the commands an embedding binary adds.
const contributedGroup = "contributed"

// commandGroups is every group, in the order the help prints them.
var commandGroups = []commandGroup{
	{everydayGroup, "Everyday commands", []string{
		"setup", "test", "up", "down", "status", "logs", "doctor",
	}},
	{"project", "Set up a project", []string{
		"start", "init", "github", "personas", "secret", "model", "explain",
	}},
	{"data", "Copy and mask your data", []string{
		"golden", "mask", "volume", "traffic",
	}},
	{"check", "Run one check", []string{
		"change", "insights", "invariants", "oracle", "load", "chaos", "explore",
		"watch", "coverage", "fidelity",
	}},
	{"environment", "Work in an environment", []string{
		"net", "inbox", "webhook", "cron", "env",
	}},
	{"agents", "Test your AI agents", []string{
		"incident", "replay", "eval",
	}},
	{"automation", "Run from CI or an agent", []string{
		"ci", "mcp",
	}},
	{"account", "Hosted service", []string{
		"login", "logout", "whoami", "token", "provider", "license",
	}},
	{"install", "Manage this install", []string{
		"update", "version", "runner", "support", "completion", "help",
	}},
	{contributedGroup, "Added by this build", nil},
}

// attachGroups gives every command its group.
//
// A command the table does not name keeps an empty group, which the help prints
// under "Other commands". It is never left out: a command nobody can find is
// worse than one under a poor heading.
func attachGroups(root *cobra.Command) {
	groupOf := map[string]string{}
	for _, g := range commandGroups {
		root.AddGroup(&cobra.Group{ID: g.id, Title: g.title})
		for _, name := range g.commands {
			groupOf[name] = g.id
		}
	}
	for _, c := range root.Commands() {
		c.GroupID = groupOf[c.Name()]
	}
	// Cobra adds these two itself when the command line runs.
	root.SetHelpCommandGroupID(groupOf["help"])
	root.SetCompletionCommandGroupID(groupOf["completion"])
}

// groupedCommands is what the help prints under each heading, leaving out
// hidden commands and empty groups.
func groupedCommands(root *cobra.Command) []helpGroup {
	byName := map[string]*cobra.Command{}
	var out []helpGroup
	rest := helpGroup{title: "Other commands"}
	contributed := map[string][]*cobra.Command{}
	for _, c := range root.Commands() {
		if !c.IsAvailableCommand() && c.Name() != "help" {
			continue
		}
		switch c.GroupID {
		case "":
			rest.commands = append(rest.commands, c)
		case contributedGroup:
			contributed[c.GroupID] = append(contributed[c.GroupID], c)
		default:
			byName[c.Name()] = c
		}
	}
	for _, g := range commandGroups {
		group := helpGroup{id: g.id, title: g.title, commands: contributed[g.id]}
		for _, name := range g.commands {
			if c, ok := byName[name]; ok {
				group.commands = append(group.commands, c)
			}
		}
		if len(group.commands) > 0 {
			out = append(out, group)
		}
	}
	if len(rest.commands) > 0 {
		out = append(out, rest)
	}
	return out
}

// helpGroup is one heading with the commands this build has for it.
type helpGroup struct {
	id       string
	title    string
	commands []*cobra.Command
}

// writeFirstScreen is what af prints on its own.
//
// The everyday commands get a line each and the rest get their name under a
// heading, so the whole tool fits on one screen and nothing is hidden. af
// --help prints the line for every command.
func writeFirstScreen(w io.Writer, root *cobra.Command, out *Output) error {
	var b strings.Builder
	b.WriteString(wrapHelp(out, root.Long))
	b.WriteString("\n")

	groups := groupedCommands(root)
	labels := 0
	for _, g := range groups {
		if g.id != everydayGroup {
			labels = max(labels, cells(g.title))
		}
	}
	more := false
	for _, g := range groups {
		if g.id == everydayGroup {
			fmt.Fprintf(&b, "\n%s\n", out.S(StyleBold, g.title))
			writeCommandLines(&b, out, g.commands, "af ")
			continue
		}
		if !more {
			more = true
			fmt.Fprintf(&b, "\n%s\n", out.S(StyleBold, "More commands"))
		}
		names := make([]string, 0, len(g.commands))
		for _, c := range g.commands {
			names = append(names, c.Name())
		}
		list := strings.Join(names, ", ")
		indent := 2 + labels + 2
		if out.Width-indent < minDetail {
			fmt.Fprintf(&b, "  %s\n    %s\n", g.title, out.Wrap(list, 4))
			continue
		}
		fmt.Fprintf(&b, "  %s  %s\n", out.padTo(g.title, labels), out.Wrap(list, indent))
	}

	fmt.Fprintf(&b, "\n%s\n", out.Wrap(
		"Run 'af --help' to see what each command does, or 'af <command> --help' for one command.", 0))
	_, err := io.WriteString(w, b.String())
	return err
}

// writeCommandLines prints one line per command, with the description hanging
// under itself when it does not fit.
func writeCommandLines(b *strings.Builder, out *Output, commands []*cobra.Command, prefix string) {
	width := 0
	for _, c := range commands {
		width = max(width, cells(prefix+c.Name()))
	}
	for _, c := range commands {
		label := "  " + out.padTo(prefix+c.Name(), width) + "  "
		b.WriteString(label)
		b.WriteString(out.Wrap(c.Short, cells(label)))
		b.WriteByte('\n')
	}
}

// commandNotes is one line about a command that af setup or af test already
// covers, printed after its description in the help and on the reference page.
//
// Separate from Long so that the sentence can be checked in one place when what
// af test covers changes.
var commandNotes = map[string]string{
	"af start":          "New here? Run 'af setup'. It does the whole first run.",
	"af init":           "New here? Run 'af setup'. It does this step and the rest of the first run.",
	"af runner install": "'af setup' does this step for you.",

	"af insights":    "'af test' runs this for you when your change needs it.",
	"af mask verify": "'af test' runs this for you when your change needs it.",
	"af load":        "'af test' runs this for you when antifailure.yaml turns it on and your change needs it.",
	"af chaos":       "'af test' runs this for you when antifailure.yaml turns it on and your change needs it.",
	"af explore":     "'af test' runs this for you when antifailure.yaml turns it on and your change needs it.",
	"af change":      "'af test' uses this to choose which checks to run.",
	"af ci":          "'af test' runs the checks your change needs and leaves the environment up. 'af ci' runs every check, then deletes it.",
}

// noteKey is where a command's note is kept on the command.
const noteKey = "antifailure.dev/note"

// attachNotes puts each note on its command.
func attachNotes(root *cobra.Command) {
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if note, ok := commandNotes[c.CommandPath()]; ok {
			if c.Annotations == nil {
				c.Annotations = map[string]string{}
			}
			c.Annotations[noteKey] = note
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
}

// NoteOf is the note a command carries, or nothing. The reference generator
// reads it.
func NoteOf(c *cobra.Command) string { return c.Annotations[noteKey] }

// NotedCommandPaths is every command the note table names, for the test that
// holds it to the command tree.
func NotedCommandPaths() []string { return SortedKeys(commandNotes) }

// GroupedCommandNames is every command the group table names, with its group,
// for the test that holds it to the command tree.
func GroupedCommandNames() map[string]string {
	out := map[string]string{}
	for _, g := range commandGroups {
		for _, name := range g.commands {
			out[name] = g.id
		}
	}
	return out
}

// unknownCommandErr is a command name that does not exist under parent.
type unknownCommandErr struct {
	parent *cobra.Command
	typed  string
}

func (e *unknownCommandErr) Error() string { return unknownCommand(e.parent, e.typed) }

func unknownCommandError(parent *cobra.Command, typed string) error {
	return &usageError{err: &unknownCommandErr{parent: parent, typed: typed}}
}

// namedUnknownCommand turns cobra's message for an unknown command into ours,
// and returns every other error as it is.
func namedUnknownCommand(ran *cobra.Command, err error) error {
	var typed, path string
	if _, scanErr := fmt.Sscanf(err.Error(), "unknown command %q for %q", &typed, &path); scanErr != nil {
		return err
	}
	if ran == nil || ran.CommandPath() != path {
		return err
	}
	return unknownCommandError(ran, typed)
}

// unknownCommand is the sentence for a command that does not exist.
//
// Cobra's own answer is a list on four lines with every command within two
// edits, so af tset offered net before test, and af put a full stop and a second
// sentence after the list. This names the closest one.
func unknownCommand(parent *cobra.Command, typed string) string {
	path := parent.CommandPath()
	// Quoted and unwrapped, so that a control character in what was typed
	// cannot reach the terminal.
	shown := strings.Trim(strconv.Quote(typed), `"`)
	if !parent.HasSubCommands() {
		return fmt.Sprintf("'%s' takes no arguments and got '%s'.", path, shown)
	}
	msg := fmt.Sprintf("There is no '%s %s' command.", path, shown)
	names := closestCommands(parent, typed)
	if len(names) == 0 {
		return msg
	}
	for i, n := range names {
		names[i] = fmt.Sprintf("'%s %s'", path, n)
	}
	last := len(names) - 1
	if last == 0 {
		return msg + " Did you mean " + names[0] + "?"
	}
	return msg + " Did you mean " + strings.Join(names[:last], ", ") + " or " + names[last] + "?"
}

// maxSuggestions is how many commands a suggestion may name. More than this is
// a list, and af --help is a better one.
const maxSuggestions = 3

// closestCommands is the nearest subcommands to a mistyped name, and only the
// nearest: a second choice that is further away is noise.
func closestCommands(parent *cobra.Command, typed string) []string {
	typed = strings.ToLower(typed)
	best := 3
	var out []string
	for _, c := range parent.Commands() {
		if !c.IsAvailableCommand() && c.Name() != "help" {
			continue
		}
		d := typoDistance(typed, c.Name())
		if len(typed) > 1 && strings.HasPrefix(c.Name(), typed) {
			d = min(d, 1)
		}
		// Changing every letter of a short word reaches any other short word.
		if d >= len(typed) || d > best {
			continue
		}
		if d < best {
			best, out = d, nil
		}
		out = append(out, c.Name())
	}
	if best > 2 || len(out) > maxSuggestions {
		return nil
	}
	return out
}

// typoDistance counts the edits between two names, where swapping two
// neighbouring letters is one edit. Plain edit distance calls it two, which
// makes tset as close to net as it is to test.
func typoDistance(a, b string) int {
	d := make([][]int, len(a)+1)
	for i := range d {
		d[i] = make([]int, len(b)+1)
		d[i][0] = i
	}
	for j := range d[0] {
		d[0][j] = j
	}
	for i := 1; i <= len(a); i++ {
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+cost)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}
	return d[len(a)][len(b)]
}
