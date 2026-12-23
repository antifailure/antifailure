package cli_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/cli"
	"github.com/antifailure/antifailure/engine/internal/clock"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
)

// Every command is in one group of the help, and every name in the group table
// is a command. A new command fails here until somebody decides where a person
// would look for it.
func TestEveryCommandHasAGroup(t *testing.T) {
	t.Parallel()
	named := cli.GroupedCommandNames()
	inTree := map[string]bool{
		// Cobra adds this one when a command line runs.
		"completion": true,
	}
	for _, c := range cli.RootForDocs().Commands() {
		inTree[c.Name()] = true
		if c.Hidden {
			continue
		}
		require.NotEmptyf(t, c.GroupID,
			"af %s has no group. Add it to commandGroups in groups.go", c.Name())
	}
	for name := range named {
		require.Truef(t, inTree[name], "commandGroups names %q, which is not a command", name)
	}
}

// The same rule against the running command line, where cobra has added its own
// commands: nothing falls under the heading for commands without a group.
func TestTheHelpListsEveryCommandOnceUnderAHeading(t *testing.T) {
	t.Parallel()
	got := runCLI(t, t.TempDir(), nil, "--help")
	require.Zero(t, got.code, got.stderr)
	require.NotContains(t, got.stdout, "Other commands")
	for name := range cli.GroupedCommandNames() {
		require.Equalf(t, 1, strings.Count(got.stdout, "\n  "+name+" "),
			"af --help should list %s once\n%s", name, got.stdout)
	}
}

// A command nobody gave a group is still printed. The test above is what stops
// one from shipping, and a build that adds one some other way must not lose it.
func TestACommandWithNoGroupIsStillListed(t *testing.T) {
	t.Parallel()
	root := cli.RootForDocs()
	root.AddCommand(&cobra.Command{Use: "stray", Short: "Has no group", Run: func(*cobra.Command, []string) {}})
	var out bytes.Buffer
	root.SetOut(&out)
	require.NoError(t, root.Help())
	require.Contains(t, out.String(), "Other commands\n  stray  Has no group")
}

func TestAContributedCommandHasItsOwnHeading(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{}, {"--help"}} {
		var out, errW bytes.Buffer
		code := cli.Execute(context.Background(), args, cli.Options{
			Stdout: &out, Stderr: &errW, Stdin: strings.NewReader(""),
			Getenv: func(string) string { return "" }, Clock: clock.NewFake(epoch), WorkDir: t.TempDir(),
			Extra: []cli.ExtraCommand{{
				Use: "sample <pack>", Short: "Sample command",
				Run: func(context.Context, []string) int { return 0 },
			}},
		})
		require.Zero(t, code, errW.String())
		require.Contains(t, out.String(), "Added by this build")
		require.Contains(t, out.String(), "sample")
	}
	require.NotContains(t, runCLI(t, t.TempDir(), nil).stdout, "Added by this build")
}

// af on its own fits on one screen and still names every command.
func TestTheFirstScreenFitsAndNamesEveryCommand(t *testing.T) {
	t.Parallel()
	got := runCLI(t, t.TempDir(), nil)
	require.Zero(t, got.code, got.stderr)

	lines := strings.Split(strings.TrimRight(got.stdout, "\n"), "\n")
	require.LessOrEqualf(t, len(lines), 40, "the first screen is %d lines\n%s", len(lines), got.stdout)

	words := map[string]bool{}
	for _, w := range strings.FieldsFunc(got.stdout, func(r rune) bool { return r == ' ' || r == ',' || r == '\n' }) {
		words[w] = true
	}
	for name := range cli.GroupedCommandNames() {
		require.Truef(t, words[name], "the first screen does not name %s\n%s", name, got.stdout)
	}

	// One way in: the sentence and the first command listed agree.
	require.Contains(t, got.stdout, "New here? Run 'af setup' in your project.")
	_, everyday, found := strings.Cut(got.stdout, "Everyday commands\n")
	require.True(t, found, got.stdout)
	require.True(t, strings.HasPrefix(everyday, "  af setup "), everyday)
}

// Color changes no text, and no line runs off the terminal.
func TestTheHelpFitsAtEveryWidthWithAndWithoutColor(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{}, {"--help"}, {"golden", "--help"}, {"load", "--help"}} {
		for _, w := range []struct {
			env   string
			width int
		}{{"40", 40}, {"80", 80}, {"120", 120}} {
			plain := runCLI(t, t.TempDir(), map[string]string{"AF_WIDTH": w.env}, args...)
			color := runCLI(t, t.TempDir(), map[string]string{
				"AF_WIDTH": w.env, "AF_FORCE_COLOR": "1", "TERM": "xterm"}, args...)
			require.NotContains(t, plain.stdout, "\x1b[")
			require.Contains(t, color.stdout, "\x1b[1m", "the headings are not styled")
			require.Equal(t, plain.stdout, ansi.Strip(color.stdout))
			// The flag table is pflag's and has a floor of its own, so the
			// narrow width is checked on the part this package lays out.
			text, _, _ := strings.Cut(plain.stdout, "\nExamples:")
			text, _, _ = strings.Cut(text, "\nFlags:")
			for _, line := range strings.Split(text, "\n") {
				require.LessOrEqualf(t, ansi.StringWidth(line), w.width, "af %v at %s: %q", args, w.env, line)
			}
		}
	}
}

func TestHelpObeysNoColor(t *testing.T) {
	t.Parallel()
	forced := map[string]string{"AF_FORCE_COLOR": "1", "TERM": "xterm"}
	require.Contains(t, runCLI(t, t.TempDir(), forced, "--help").stdout, "\x1b[")
	require.NotContains(t, runCLI(t, t.TempDir(), forced, "--help", "--no-color").stdout, "\x1b[")
}

func TestSwitchesAreShownTheWayPeopleTypeThem(t *testing.T) {
	t.Parallel()
	got := runCLI(t, t.TempDir(), nil, "down", "--help")
	require.Contains(t, got.stdout, "  -q, --quiet  ")
	require.NotContains(t, got.stdout, "[=true|false]")
}

// A name that does not exist gets one sentence, the right suggestion and the
// exit code for a usage error, however it was typed.
func TestAMistypedCommandSuggestsTheRightOne(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		typed string
		want  string
	}{
		{"tset", "There is no 'af tset' command. Did you mean 'af test'?"},
		{"stauts", "There is no 'af stauts' command. Did you mean 'af status'?"},
		{"SETUP", "There is no 'af SETUP' command. Did you mean 'af setup'?"},
		{"st", "There is no 'af st' command. Did you mean 'af start' or 'af status'?"},
		{"log", "There is no 'af log' command. Did you mean 'af login', 'af logout' or 'af logs'?"},
		{"zzzz", "There is no 'af zzzz' command."},
		// Two edits reach any two letter command from any two letters.
		{"zz", "There is no 'af zz' command."},
		// A hidden command is never offered.
		{"workloda", "There is no 'af workloda' command."},
		{"help tset", "There is no 'af tset' command. Did you mean 'af test'?"},
		{"golden refesh", "There is no 'af golden refesh' command. Did you mean 'af golden refresh'?"},
		{"golden refesh --help", "There is no 'af golden refesh' command. Did you mean 'af golden refresh'?"},
		{"help golden refesh", "There is no 'af golden refesh' command. Did you mean 'af golden refresh'?"},
		{"load compre", "There is no 'af load compre' command. Did you mean 'af load compare'?"},
		{"up foo", "'af up' takes no arguments and got 'foo'."},
	} {
		t.Run(c.typed, func(t *testing.T) {
			t.Parallel()
			got := runCLI(t, t.TempDir(), map[string]string{"AF_WIDTH": "200"}, strings.Fields(c.typed)...)
			require.Equal(t, int(aferrors.ExitUsage), got.code)
			require.Empty(t, got.stdout)
			first, rest, _ := strings.Cut(got.stderr, "\n")
			require.Equal(t, "Usage: "+c.want, first)
			require.Contains(t, rest, "More:")
		})
	}
}

// What was typed reaches the terminal escaped.
func TestAMistypedCommandCannotWriteToTheTerminal(t *testing.T) {
	t.Parallel()
	got := runCLI(t, t.TempDir(), nil, "te\x1b[2Jst")
	require.Equal(t, int(aferrors.ExitUsage), got.code)
	require.NotContains(t, got.stderr, "\x1b")
}

// Every command that only holds other commands refuses a name it does not have.
// Cobra prints the help and exits 0, so a script with a typo passes.
func TestEveryParentCommandRefusesAnUnknownSubcommand(t *testing.T) {
	t.Parallel()
	var commands []*cobra.Command
	collectCommands(cli.RootForDocs(), &commands)
	checked := 0
	for _, c := range commands {
		if !c.HasSubCommands() {
			continue
		}
		// A command with an argument of its own, such as af replay <scenario>,
		// cannot tell a mistyped subcommand from that argument.
		if strings.ContainsAny(c.Use, "<[") {
			continue
		}
		checked++
		if c.Runnable() {
			require.NotNilf(t, c.Args, "%s runs and ignores a mistyped subcommand", c.CommandPath())
			require.Errorf(t, c.Args(c, []string{"zzzz"}), "%s accepts a mistyped subcommand", c.CommandPath())
			continue
		}
		got := runCLI(t, t.TempDir(), nil, append(strings.Fields(c.CommandPath())[1:], "zzzz")...)
		require.Equalf(t, int(aferrors.ExitUsage), got.code, "%s zzzz", c.CommandPath())
	}
	require.Greater(t, checked, 10)
}

// A note names a command that exists, and the help prints it.
func TestEveryCommandNoteIsPrinted(t *testing.T) {
	t.Parallel()
	var commands []*cobra.Command
	collectCommands(cli.RootForDocs(), &commands)
	notes := map[string]string{}
	for _, c := range commands {
		notes[c.CommandPath()] = cli.NoteOf(c)
	}
	require.NotEmpty(t, cli.NotedCommandPaths())
	for _, path := range cli.NotedCommandPaths() {
		require.NotEmptyf(t, notes[path], "commandNotes names %q, which is not a command", path)
		got := runCLI(t, t.TempDir(), nil, append(strings.Fields(path)[1:], "--help")...)
		require.Contains(t, prose(got.stdout), notes[path])
	}
}
