package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"text/template"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"golang.org/x/term"

	"github.com/antifailure/antifailure/engine/internal/auth"
	"github.com/antifailure/antifailure/engine/internal/clock"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/events"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/internal/state"
	"github.com/antifailure/antifailure/engine/pkg/emulator"
	"github.com/antifailure/antifailure/engine/pkg/extension"
)

// Version information, set by the linker at release time.
//
// Every variable in this group is stamped by tools/release/build.sh, and
// tools/ldcheck fails a build in which one of them is not. Edition used to sit
// here and nothing stamped it, so af version read "community" out of a variable
// no build ever wrote while af license status, in the same enterprise binary,
// correctly reported enterprise. The edition is not a build time string: it is
// what the running binary attached to its context, and declaredEdition is the
// one place that answers it.
var (
	Version   = "dev"
	Commit    = "none"
	BuildDate = "unknown"
)

// Env carries everything a command needs that is not a flag.
//
// It exists so that no command reaches for a package level variable, a global
// logger, or os.Stdout directly. Every command is therefore runnable in a test
// with substituted streams, a fake clock, and a scratch directory, which is
// what makes the snapshot tests possible at all.
type Env struct {
	Out      *Output
	Clock    clock.Clock
	Redactor *redact.Redactor
	Bus      *events.Bus
	// WorkDir is where the command runs. It is resolved once so that no
	// command calls os.Getwd and gets a different answer than its sibling.
	WorkDir string
	// Getenv reads the process environment. Injecting it keeps environment
	// handling testable and makes every read auditable.
	Getenv func(string) string
	// Stdin is the input stream, for interactive prompts.
	Stdin io.Reader
	// Credentials is where the personal token lives. Nil means this
	// platform's own store; read through CredentialStore, never directly.
	Credentials *auth.Store
	// Progress is the status line a long run reports through, built on first
	// use and closed once at the end of Execute. Nothing outside the lifecycle
	// helpers should touch it.
	Progress *Progress
	// Ring is the OS credential store model keys are kept in. Nil means this
	// platform's own; read through Keyring, never directly, for the same
	// reason Credentials is: on macOS the real one is the login keychain and a
	// test that could reach past this would write to the developer's.
	Ring secrets.Keyring
	// mistyped is the error for a subcommand that does not exist, set where the
	// help would have been printed and reported by Execute.
	mistyped error
}

// Keyring is the credential store a model key is written to and read from.
func (e *Env) Keyring() secrets.Keyring {
	if e.Ring != nil {
		return e.Ring
	}
	return secrets.NewSystemKeyring()
}

// CredentialStore is where af login put the token.
//
// One accessor rather than auth.NewStore() at each call site, so that a test
// can substitute an in-memory keyring and a temporary directory in one place
// and no command can reach past it to the real one by accident.
func (e *Env) CredentialStore() *auth.Store {
	if e.Credentials != nil {
		return e.Credentials
	}
	return auth.NewStore()
}

// Interactive reports whether there is a terminal to ask a question on.
//
// A command that needs an answer and has no terminal must refuse rather than
// read, because a read from a closed or piped stdin either returns nothing
// forever or returns end of file immediately, and both look like a hang or a
// wrong answer to whoever is watching a CI log.
//
// The test is an ioctl on the descriptor, not the character device bit. That
// bit is set for /dev/null, so `af init < /dev/null`, which is how a CI job
// runs a command it does not intend to answer, looked interactive: every
// question was asked into nowhere, every read returned end of file, and the
// defaults went in silently. secret.go has always used term.IsTerminal for
// exactly this reason and this is the same question.
func (e *Env) Interactive() bool {
	f, ok := e.Stdin.(*os.File)
	if !ok {
		return false
	}
	return term.IsTerminal(int(f.Fd()))
}

// Options configure the root command.
type Options struct {
	Stdout io.Writer
	Stderr io.Writer
	Stdin  io.Reader
	Getenv func(string) string
	Clock  clock.Clock
	// WorkDir overrides the working directory. Tests set it; the binary does
	// not, and reads the process directory instead.
	WorkDir string
	// Keyring overrides the OS credential store. Tests set it so that storing
	// a model key cannot reach the developer's real keychain. A ring that
	// reports secrets.ErrKeyringUnavailable is how a machine with no
	// credential store at all is modelled.
	Keyring secrets.Keyring
	// Extra are commands contributed by a binary that embeds this one.
	//
	// It exists so that the enterprise binary's own commands appear in af
	// --help rather than being intercepted before the command tree is built. A
	// command a user cannot discover is a command that does not exist for most
	// of the people it was written for.
	//
	// Deliberately a plain struct rather than a cobra command: cobra is an
	// implementation detail of this package and putting it in a signature an
	// external module fills in would make it a public dependency for ever. A
	// contributed command gets a name, help text, and a function; anything more
	// belongs in this tree.
	//
	// A contributed name that collides with a built-in one is ignored, so that
	// an embedding binary cannot replace af down with something of its own.
	Extra []ExtraCommand

	// Credentials is where af login, af logout, af whoami and af provider read
	// and write the personal token. Nil means the platform's own store.
	//
	// Injected for the same reason Getenv and Clock are: without it, a test of
	// any command that reads a credential writes to the developer's keychain,
	// prompts them for it on macOS, and leaves a token behind on a shared CI
	// machine. So those commands had no end-to-end test at all, which is
	// exactly the gap that lets a broken command ship looking fine.
	Credentials *auth.Store
}

// ExtraCommand is a command contributed by an embedding binary.
type ExtraCommand struct {
	// Use is the command line, as "compliance <pack>".
	Use string
	// Short is the one line in af --help.
	Short string
	// Long is the help text for this command.
	Long string
	// Run receives the arguments after the command's own name and returns an
	// exit code, the same contract Execute has.
	Run func(ctx context.Context, args []string) int
}

// Name is the first word of Use, which is what the command is called.
func (e ExtraCommand) Name() string {
	if i := strings.IndexByte(e.Use, ' '); i > 0 {
		return e.Use[:i]
	}
	return e.Use
}

// Execute runs the command line and returns the process exit code.
//
// It never calls os.Exit itself. Returning the code means main is the only
// place the process ends, which keeps every command testable and keeps
// deferred cleanup running.
func Execute(ctx context.Context, args []string, opts Options) int {
	if opts.Stdout == nil {
		opts.Stdout = os.Stdout
	}
	if opts.Stderr == nil {
		opts.Stderr = os.Stderr
	}
	if opts.Stdin == nil {
		opts.Stdin = os.Stdin
	}
	if opts.Getenv == nil {
		opts.Getenv = os.Getenv
	}
	if opts.Clock == nil {
		opts.Clock = clock.New()
	}

	// The emulators this build ships, put where the engine looks for one.
	//
	// An emulate rule is resolved through the extension registry and through
	// nothing else, on purpose: the manifest names an emulator and the
	// registration supplies the image, the digest, the port and the
	// variables, so a repository cannot decide what answers for
	// s3.amazonaws.com inside an environment. That means an emulator this
	// repository ships has to arrive the same way one written outside it
	// does, and a declaration nobody registers is a provider named and not
	// built. Here rather than in an init, because a package that registers
	// itself into a process wide registry as a side effect of being imported
	// is a registration nobody can see at the call site and no test can
	// choose not to have. A name already registered is left alone, so a build
	// that plugged in its own licensed image keeps it.
	emulator.RegisterBuiltin(extension.Default)

	out := NewOutput(opts.Stdout, opts.Stderr)
	out.Color = DetectColor(opts.Stdout, opts.Getenv)
	// Decided here, once, for the same reason colour is: every command asks
	// the Output how wide a line may be, and a command that measured the
	// terminal for itself would be a command that disagrees with its sibling
	// about where the right margin is.
	out.Width = DetectWidth(opts.Stdout, opts.Getenv)
	out.TTY = DetectTTY(opts.Stdout, opts.Getenv)
	out.Stage = out.TTY && out.Color && opts.Getenv("AF_STAGE") != "off"
	// The one exception to measuring once: the status line is rewritten in
	// place, and a line rewritten in place has to fit the terminal as it is at
	// that second, not as it was when the command began.
	out.LiveWidth = TerminalWidth(opts.Stdout)

	env := &Env{
		Out:         out,
		Clock:       opts.Clock,
		Redactor:    redact.New(),
		Getenv:      opts.Getenv,
		Stdin:       opts.Stdin,
		WorkDir:     opts.WorkDir,
		Credentials: opts.Credentials,
		Ring:        opts.Keyring,
	}
	if env.WorkDir == "" {
		wd, err := os.Getwd()
		if err != nil {
			out.Error(fmt.Errorf("cli: resolve the working directory: %w", err))
			return int(aferrors.ExitFailure)
		}
		env.WorkDir = wd
	}

	root := newRootCommand(env)
	addExtraCommands(root, opts.Extra)
	// Never nil. Cobra treats a nil slice as "take the process's arguments",
	// which for a function that was handed an argument list is a surprising
	// thing to do and, inside a test binary, means the test runner's own flags
	// reach the command tree. That produced a failure that appeared only when
	// somebody added a flag to the test binary, which is a long way from the
	// cause.
	if args == nil {
		args = []string{}
	}
	root.SetArgs(args)
	root.SetOut(opts.Stdout)
	root.SetErr(opts.Stderr)

	// Here, once, because any command that opens the local database can be the
	// one that finds it corrupt.
	ctx = state.WithRebuildNotice(ctx, func(path, backup string) {
		out.Notice(aferrors.Coded(aferrors.AFRUN011, "path", path, "backup", backup))
	})

	// ExecuteContextC rather than ExecuteContext, for the command it hands
	// back. A usage error is the one failure where the useful thing to print
	// is not the error at all, it is what the command actually takes, and
	// without the command there is nothing to print it from.
	ran, err := root.ExecuteContextC(ctx)
	// Closed here rather than in each command, because the status line is a
	// goroutine rewriting the last line of the terminal and every path out of
	// every command has to stop it. Eleven commands build an orchestrator; the
	// one that forgot would leave a line being rewritten underneath whatever
	// was printed next, including the error that ended the run.
	if env.Progress != nil {
		env.Progress.Close()
	}
	if err == nil {
		err = env.mistyped
	}
	if err == nil {
		// A command that could not write what it was asked to write did not
		// succeed. Reporting zero here tells a script that the output it just
		// failed to receive is complete, which is the one thing it must not
		// be told. The error goes to stderr because stdout is the stream that
		// is broken.
		if writeErr := out.WriteErr(); writeErr != nil {
			_, _ = fmt.Fprintf(opts.Stderr, "af: could not write output: %v\n", writeErr)
			return int(aferrors.ExitFailure)
		}
		return int(aferrors.ExitSuccess)
	}

	// A command that already rendered its own report, such as doctor, exits
	// non zero without a second message. Printing one would either duplicate
	// the report or, in JSON mode, emit a second document into a stream a
	// script is parsing.
	var quiet *silentError
	if aferrors.As(err, &quiet) {
		return int(quiet.ExitCode())
	}

	// A usage error is cobra's, and it has already printed the usage. Anything
	// else is ours and gets the code, cause, and next step rendering.
	var usage *usageError
	if aferrors.As(err, &usage) || isUsageMessage(err) {
		renderUsageError(out, ran, namedUnknownCommand(ran, err))
		return int(aferrors.ExitUsage)
	}
	if out.Format == FormatJSON {
		_ = out.JSON(ErrorDocument(err))
	} else {
		out.Error(err)
	}
	return int(aferrors.ExitCodeOf(err))
}

// renderUsageError says what the command takes, not just that it was typed
// wrong.
//
// Cobra's own message for the most common mistake in this tree is "accepts 2
// arg(s), received 1", printed alone, with no usage line and no example. It
// names the count and nothing else: not which two arguments, not what they
// look like, not where to find out. Every command that takes an argument
// failed that way, which is twenty four of them.
//
// So the shape is the same one the error renderer uses, because it is the same
// question being answered: what happened, what to do, where to read more.
//
// Writes are not checked, for the same reason as Output.Error: this is the
// path that reports a failure, and a broken error stream leaves nowhere to
// report that to. The exit code is what the caller reads.
func renderUsageError(o *Output, cmd *cobra.Command, err error) {
	name := "af"
	if cmd != nil {
		name = cmd.CommandPath()
	}
	_, _ = fmt.Fprintf(o.Err, "%s %s\n",
		o.S(StyleBad, "Usage:"), o.Wrap(plainUsage(name, err.Error()), len("Usage: ")))
	if cmd == nil {
		return
	}
	// A command that does not exist: the list is what helps, and there is no
	// usage to print for it.
	var unknown *unknownCommandErr
	if aferrors.As(err, &unknown) && unknown.parent.HasSubCommands() {
		_, _ = fmt.Fprintf(o.Err, "  %s  %s\n", o.S(StyleDim, "More:"),
			o.S(StyleDim, unknown.parent.CommandPath()+" --help lists every command"))
		return
	}
	// A command that was never named has no usage worth printing: "Takes: af
	// [flags]" answers a question nobody asked. The list of commands is what
	// somebody who typed a name that does not exist actually wants.
	if cmd.Parent() == nil {
		_, _ = fmt.Fprintf(o.Err, "  %s  %s\n",
			o.S(StyleDim, "More:"), o.S(StyleDim, "af --help lists every command"))
		return
	}
	if line := strings.TrimSpace(cmd.UseLine()); line != "" {
		_, _ = fmt.Fprintf(o.Err, "  %s %s\n", o.S(StyleBold, "Takes:"), line)
	}
	// The first example only. A usage error is read in a hurry and the point
	// is one line somebody can copy, not the catalogue that af <command>
	// --help already holds.
	if ex := firstExample(cmd.Example); ex != "" {
		_, _ = fmt.Fprintf(o.Err, "  %s   %s\n", o.S(StyleBold, "Try:"), ex)
	}
	_, _ = fmt.Fprintf(o.Err, "  %s  %s\n",
		o.S(StyleDim, "More:"), o.S(StyleDim, cmd.CommandPath()+" --help"))
}

// plainUsage rewrites cobra's argument count messages as English.
//
// "accepts 2 arg(s), received 1" names a count and nothing else: not the
// command, not which two arguments, not what they look like. It is also not a
// sentence. Every other message a user sees from this tool is one, and the
// arithmetic notation in the middle of it is the tell that this particular
// message was never written by anybody, it just leaked out of a library.
//
// Anything not recognised passes through unchanged rather than being mangled
// into something that reads well and says the wrong thing.
func plainUsage(name, msg string) string {
	var want, got int
	switch {
	case matchCounts(msg, "accepts %d arg(s), received %d", &want, &got):
		return fmt.Sprintf("%s takes %s and got %d.", name, plural(want, "argument", "arguments"), got)
	case matchCounts(msg, "accepts at most %d arg(s), received %d", &want, &got):
		return fmt.Sprintf("%s takes at most %s and got %d.", name, plural(want, "argument", "arguments"), got)
	case matchCounts(msg, "requires at least %d arg(s), only received %d", &want, &got):
		return fmt.Sprintf("%s needs at least %s and got %d.", name, plural(want, "argument", "arguments"), got)
	}
	return msg
}

// matchCounts reads two numbers out of a message with a known shape.
func matchCounts(msg, format string, a, b *int) bool {
	n, err := fmt.Sscanf(msg, format, a, b)
	return err == nil && n == 2
}

// firstExample is the first runnable line of a command's examples.
func firstExample(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			return line
		}
	}
	return ""
}

// isUsageMessage recognises the errors cobra produces for a command line that
// does not parse.
//
// Matching on the message is unpleasant, and the alternative is worse: cobra
// returns plain errors for these, so without the check they exit 1, which is
// the code for "the command ran and failed" rather than "you typed it wrong".
// Scripts branch on that difference.
func isUsageMessage(err error) bool {
	msg := err.Error()
	for _, prefix := range []string{
		"unknown command",
		"unknown flag",
		"unknown shorthand flag",
		"flag needs an argument",
		"invalid argument",
		"accepts ",
		"requires at least",
		"unknown subcommand",
	} {
		if strings.HasPrefix(msg, prefix) {
			return true
		}
	}
	return false
}

// usageError marks an error that cobra has already reported as usage.
type usageError struct{ err error }

func (e *usageError) Error() string { return e.err.Error() }
func (e *usageError) Unwrap() error { return e.err }

func newRootCommand(env *Env) *cobra.Command {
	var (
		formatFlag   string
		quiet        bool
		verbose      bool
		workDirFlag  string
		noColor      bool
		versionFlag  bool
		versionShort bool
	)

	root := &cobra.Command{
		Use:   "af",
		Short: "A temporary copy of your app for every pull request",
		Long: strings.TrimSpace(`
Antifailure makes a temporary copy of your app, called an app copy, so you can
test a change before you merge it. It has your services and a copy of your
database with personal details replaced. Outside calls are blocked by default,
and you choose which APIs to allow or mock.

New here? Run 'af setup' in your project.
`),
		SilenceUsage:  true,
		SilenceErrors: true,
		// unknownCommand writes the suggestion. Cobra's is a list that does not
		// fit in a sentence.
		DisableSuggestions: true,
		// A command with no subcommand prints help rather than an error,
		// because "af" alone is how people find out what it does.
		RunE: func(cmd *cobra.Command, args []string) error {
			// Before the help, because af --version is the first thing typed
			// after an installer finishes and answering it with the manual is
			// how this looked broken. It delegates to the same writeVersion
			// af version calls, so the two spellings cannot drift.
			if versionFlag {
				return writeVersion(cmd.Context(), env, versionShort)
			}
			// --short on its own would otherwise fall through to the help,
			// which is a flag that silently means something it does not say.
			if versionShort {
				return &usageError{err: fmt.Errorf(
					"--short prints the version number on its own, so it needs --version")}
			}
			if len(args) == 0 {
				return writeFirstScreen(cmd.OutOrStdout(), cmd, env.Out)
			}
			return unknownCommandError(cmd, args[0])
		},
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			switch Format(formatFlag) {
			case FormatText, FormatJSON:
				env.Out.Format = Format(formatFlag)
			default:
				return &usageError{err: fmt.Errorf(
					"the output format %q is not recognised; use text or json", formatFlag)}
			}
			env.Out.Quiet = quiet
			env.Out.Verbose = verbose
			if noColor || env.Out.Format == FormatJSON {
				env.Out.Color = false
			}
			if workDirFlag != "" {
				abs, err := filepath.Abs(workDirFlag)
				if err != nil {
					return fmt.Errorf("cli: resolve %s: %w", workDirFlag, err)
				}
				if st, err := os.Stat(abs); err != nil || !st.IsDir() {
					return &usageError{err: fmt.Errorf("%s is not a directory", workDirFlag)}
				}
				env.WorkDir = abs
			}
			return nil
		},
	}

	root.PersistentFlags().StringVarP(&formatFlag, "output", "o", "text",
		"Output format: text or json")
	root.PersistentFlags().BoolVarP(&quiet, "quiet", "q", false,
		"Print only the result")
	root.PersistentFlags().BoolVarP(&verbose, "verbose", "v", false,
		"Also print the cause of an error")
	root.PersistentFlags().StringVarP(&workDirFlag, "directory", "C", "",
		"Run as if you started in this directory")
	root.PersistentFlags().BoolVar(&noColor, "no-color", false,
		"Do not use color")

	// Local to the root rather than persistent, so no subcommand inherits a
	// --version or a --short it does not implement.
	//
	// No -v shorthand. -v is already the shorthand for --verbose on every
	// command in this tree, and moving it would break a documented flag to save
	// six keystrokes on one. Somebody who types af -v gets the help today
	// because a bare af prints the help, not because the letter is unhandled.
	root.Flags().BoolVar(&versionFlag, "version", false,
		"Print the version, commit, and edition")
	root.Flags().BoolVar(&versionShort, "short", false,
		"With --version, print only the version number")

	root.AddCommand(
		newStartCommand(env),
		newInitCommand(env),
		newSetupCommand(env),
		newGitHubCommand(env),
		newUpCommand(env),
		newDownCommand(env),
		newStatusCommand(env),
		newLogsCommand(env),
		newTestCommand(env),
		newWatchCommand(env),
		newExploreCommand(env),
		newLoadCommand(env),
		newTrafficCommand(env),
		newCoverageCommand(env),
		newGoldenCommand(env),
		newVolumeCommand(env),
		newMaskCommand(env),
		newNetCommand(env),
		newWebhookCommand(env),
		newCronCommand(env),
		newInboxCommand(env),
		newPersonasCommand(env),
		newInsightsCommand(env),
		newChangeCommand(env),
		newOracleCommand(env),
		newIncidentCommand(env),
		newReplayCommand(env),
		newEvalCommand(env),
		newWorkloadCommand(env),
		newInvariantsCommand(env),
		newChaosCommand(env),
		newFidelityCommand(env),
		newEnvCommand(env),
		newExplainCommand(env),
		newDoctorCommand(env),
		newUpdateCommand(env),
		newSupportCommand(env),
		newCICommand(env),
		newMCPCommand(env),
		newRunnerCommand(env),
		newSecretCommand(env),
		newModelCommand(env),
		newProviderCommand(env),
		newTokenCommand(env),
		newLoginCommand(env),
		newLogoutCommand(env),
		newWhoamiCommand(env),
		newLicenseCommand(env),
		newVersionCommand(env),
	)
	attachExamples(root)
	attachNotes(root)
	attachGroups(root)
	setHelpRendering(root, env)
	// A flag that does not parse is a usage error, not a failure of the
	// command, and the exit code has to say so.
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return &usageError{err: err}
	})
	return root
}

// WithSignals returns a context cancelled by an interrupt, a channel closed by
// a second one, and a function that stops listening.
//
// The contract at the command boundary: the first signal cancels the root
// context so that in flight work rolls back and teardown runs. The second
// closes the forced channel, which Run turns into an exit with code 10 and the
// journal intact, because a user pressing control C twice means "stop now",
// and the journal is what makes stopping now safe: everything was recorded
// before it was made, so af down still knows what to remove.
//
// A channel rather than a function that reports whether a second signal has
// arrived, because the caller has to be able to WAIT on it. A second interrupt
// matters in exactly the case where the command it is trying to stop has not
// noticed the first one, and a command that is not coming back is never going
// to poll. The poll shape was the whole reason this went unwired: there was no
// moment at which anything could usefully have called it.
func WithSignals(ctx context.Context) (context.Context, <-chan struct{}, func()) {
	ctx, cancel := context.WithCancel(ctx)
	ch := make(chan os.Signal, 2)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)

	forced := make(chan struct{})
	// Closed by stop, so that the watcher ends with the run rather than
	// blocking for ever on a channel nothing will send to again. A goroutine
	// per call that never returns is a leak in any process that sets up
	// signals more than once, and a failure in any test of this package.
	done := make(chan struct{})
	go func() {
		select {
		case <-ch:
			cancel()
		case <-done:
			return
		}
		select {
		case <-ch:
			close(forced)
		case <-done:
		}
	}()

	var once sync.Once
	stop := func() {
		once.Do(func() {
			signal.Stop(ch)
			close(done)
			cancel()
		})
	}
	return ctx, forced, stop
}

// Run executes the command line and returns the exit code, abandoning the
// command if a second interrupt arrives first.
//
// This is where control C twice becomes an exit. Execute waits for the command
// to return, and the command a user is trying to stop by pressing it twice is
// by definition one that is not returning: a provider call with no deadline, a
// pull of an image the size of a database, an agent mid step. So the wait
// happens here, against the forced channel, and the exit code is produced out
// from under a command that is still running.
//
// Abandoning it is safe for the one reason the journal exists: every resource
// is written down before it is created, so nothing that was made is unknown to
// af down, whether or not the command that made it got to finish. That is why
// the second interrupt can be honoured at all rather than merely wished for.
//
// forced may be nil, which means a caller that does not handle signals, and
// Run then behaves exactly as Execute does.
func Run(ctx context.Context, forced <-chan struct{}, args []string, opts Options) int {
	sweepAtStart()
	done := make(chan int, 1)
	go func() { done <- Execute(ctx, args, opts) }()

	select {
	case code := <-done:
		return code
	case <-forced:
		stderr := opts.Stderr
		if stderr == nil {
			stderr = os.Stderr
		}
		// Stderr, and not the Output renderer: the command being abandoned
		// still holds stdout and may be part way through a document a script
		// is parsing. Saying where the resources went is the whole value of
		// being allowed to stop here, so it is said plainly.
		_, _ = fmt.Fprintln(stderr, "af: stopped on the second interrupt. Anything already created is recorded in the journal; run 'af down' to remove it.")
		return int(aferrors.ExitInterruptedDirty)
	}
}

// setHelpRendering makes the help and usage pages fit the terminal.
//
// Two problems, one mechanism. Cobra prints Long verbatim, so the width of
// every help page in this tool was whatever the person who wrote it happened
// to have; and it pads its flag table and its command list without wrapping
// either. At forty columns the terminal breaks all three mid word, and at two
// hundred they are a ribbon down the left of an empty screen.
//
// The templates are compiled here, with their own function map, rather than
// through cobra.AddTemplateFunc. That function writes to a package level map
// shared by every command tree in the process, which the race detector catches
// the moment two Executes overlap, and which would have a second Execute's
// terminal width silently deciding the layout of the first one's help. An
// embedding binary is entitled to run this more than once.
func setHelpRendering(root *cobra.Command, env *Env) {
	out := env.Out
	funcs := template.FuncMap{
		"trimTrailingWhitespaces": func(s string) string {
			return strings.TrimRight(s, " \t\n")
		},
		"wrapped": func(s string) string { return wrapHelp(out, s) },
		"heading": func(s string) string { return out.S(StyleBold, s) },
		"note":    NoteOf,
		// pflag already has the wrapped form of a flag table and cobra's
		// template simply never called it. Trailing spaces come off each line
		// because pflag pads the name column to a fixed width and, when it
		// wraps, leaves that padding on a line with nothing after it:
		// invisible on a screen and a diff full of whitespace anywhere the
		// help text is captured.
		"flags": func(set *pflag.FlagSet) string {
			lines := strings.Split(plainFlags(set).FlagUsagesWrapped(out.Width), "\n")
			for i := range lines {
				lines[i] = strings.TrimRight(lines[i], " ")
			}
			return strings.TrimRight(strings.Join(lines, "\n"), "\n")
		},
		// The command list has no wrapped form in cobra at all. The root's is
		// printed in groups; a command with a few subcommands needs none.
		"commands": func(c *cobra.Command) string {
			var b strings.Builder
			if c.HasParent() {
				b.WriteString(out.S(StyleBold, "Commands:") + "\n")
				var subs []*cobra.Command
				for _, sub := range c.Commands() {
					if sub.IsAvailableCommand() {
						subs = append(subs, sub)
					}
				}
				writeCommandLines(&b, out, subs, "")
				return strings.TrimRight(b.String(), "\n")
			}
			for _, g := range groupedCommands(c) {
				b.WriteString(out.S(StyleBold, g.title) + "\n")
				writeCommandLines(&b, out, g.commands, "")
				b.WriteByte('\n')
			}
			return strings.TrimRight(b.String(), "\n")
		},
	}
	help := template.Must(template.New("help").Funcs(funcs).Parse(helpTemplate))
	usage := template.Must(template.New("usage").Funcs(funcs).Parse(usageTemplate))

	// The help command answers a name that does not exist the way af does.
	// Cobra's prints "Unknown help topic", then every command, and exits 0.
	root.InitDefaultHelpCmd()
	for _, c := range root.Commands() {
		if c.Name() != "help" {
			continue
		}
		c.Run = nil
		c.RunE = func(_ *cobra.Command, args []string) error {
			target, rest, err := root.Find(args)
			if err != nil {
				return namedUnknownCommand(target, err)
			}
			if target.HasSubCommands() && len(rest) > 0 {
				return unknownCommandError(target, rest[0])
			}
			target.InitDefaultHelpFlag()
			return target.Help()
		}
	}
	// Set on the root only. Cobra walks up to the parent for both, so every
	// command in the tree renders through these.
	root.SetHelpFunc(func(c *cobra.Command, _ []string) {
		// Cobra answers af golden refesh with the help for af golden and exit
		// code 0, so a script with a typo in it passes. Execute reports it.
		if !c.Runnable() && c.HasSubCommands() && c.Flags().NArg() > 0 {
			env.mistyped = unknownCommandError(c, c.Flags().Arg(0))
			return
		}
		// Help is printed before the flags are applied, so af --help
		// --no-color has to be read here.
		if f := c.Root().PersistentFlags().Lookup("no-color"); f != nil && f.Value.String() == "true" {
			out.Color = false
		}
		_ = help.Execute(c.OutOrStdout(), c)
	})
	root.SetUsageFunc(func(c *cobra.Command) error {
		return usage.Execute(c.OutOrStderr(), c)
	})
}

// wrapHelp fits a command's description to the terminal.
//
// Long is wrapped at render time rather than rewritten, because the generated
// command reference reads it directly and must keep the paragraphs the author
// wrote rather than one terminal's idea of where they end. An indented paragraph
// is left alone: those are worked fragments, where the alignment is the meaning.
func wrapHelp(out *Output, s string) string {
	var paras []string
	for _, para := range strings.Split(strings.TrimSpace(s), "\n\n") {
		if strings.HasPrefix(para, " ") || strings.Contains(para, "\n ") {
			paras = append(paras, para)
			continue
		}
		// The author's line breaks come out first. Kept, they break every
		// other line short on a terminal narrower than the author's.
		paras = append(paras, out.Wrap(strings.Join(strings.Fields(para), " "), 0))
	}
	return strings.Join(paras, "\n\n")
}

// plainFlags is the same flags without the "[=true|false]" pflag prints after
// every switch. It made --help read "--help[=true|false]" on every page, and
// nobody types it. Both forms still work.
func plainFlags(set *pflag.FlagSet) *pflag.FlagSet {
	out := pflag.NewFlagSet("", pflag.ContinueOnError)
	out.SortFlags = set.SortFlags
	set.VisitAll(func(f *pflag.Flag) {
		shown := *f
		if f.Value.Type() == "bool" {
			shown.Value = switchValue{f.Value}
		}
		out.AddFlag(&shown)
	})
	return out
}

// switchValue hides the method pflag looks for when it decides to print
// "[=true|false]".
type switchValue struct{ pflag.Value }

const helpTemplate = `{{with (or .Long .Short)}}{{. | wrapped | trimTrailingWhitespaces}}

{{end}}{{with (note .)}}{{wrapped .}}

{{end}}{{if or .Runnable .HasSubCommands}}{{.UsageString}}{{end}}`

const usageTemplate = `{{heading "Usage:"}}{{if .Runnable}}
  {{.UseLine}}{{end}}{{if .HasAvailableSubCommands}}
  {{.CommandPath}} [command]{{end}}{{if gt (len .Aliases) 0}}

{{heading "Aliases:"}}
  {{.NameAndAliases}}{{end}}{{if .HasExample}}

{{heading "Examples:"}}
{{.Example}}{{end}}{{if .HasAvailableSubCommands}}

{{commands .}}{{end}}{{if .HasAvailableLocalFlags}}

{{heading "Flags:"}}
{{flags .LocalFlags}}{{end}}{{if .HasAvailableInheritedFlags}}

{{heading "Global flags:"}}
{{flags .InheritedFlags}}{{end}}{{if .HasAvailableSubCommands}}

{{wrapped (printf "Run '%s [command] --help' for more about a command." .CommandPath)}}{{end}}
`

// RootForDocs builds the command tree for the reference generator.
//
// It exists because the generator has to read the same tree the binary serves,
// and the tree is built inside Execute alongside a great deal of runtime setup
// it has no business doing: no working directory, no clock, no output.
//
// Nothing here runs a command. The generator reads names, descriptions, and
// flags, so the environment it is given only has to be non-nil, and giving it
// a real one would mean generating documentation could touch a Docker daemon.
func RootForDocs() *cobra.Command {
	return newRootCommand(&Env{
		Out:      NewOutput(io.Discard, io.Discard),
		Clock:    clock.New(),
		Redactor: redact.New(),
		Getenv:   func(string) string { return "" },
		Stdin:    strings.NewReader(""),
		WorkDir:  ".",
	})
}

// addExtraCommands attaches an embedding binary's commands.
//
// A name that already exists is refused rather than replaced. An embedding
// binary that could shadow af down with its own implementation would be a
// binary where the documented behaviour of a command depends on which build
// somebody is holding, and there is no version of that which ends well.
func addExtraCommands(root *cobra.Command, extra []ExtraCommand) {
	existing := map[string]bool{}
	for _, cmd := range root.Commands() {
		existing[cmd.Name()] = true
	}
	for _, e := range extra {
		if e.Run == nil || e.Use == "" || existing[e.Name()] {
			continue
		}
		contributed := e
		root.AddCommand(&cobra.Command{
			Use:                contributed.Use,
			GroupID:            contributedGroup,
			Short:              contributed.Short,
			Long:               contributed.Long,
			DisableFlagParsing: true,
			RunE: func(cmd *cobra.Command, args []string) error {
				if code := contributed.Run(cmd.Context(), args); code != 0 {
					// Carried as a silent error rather than returned as a code,
					// because Execute turns errors into codes and a second path
					// out of a command is a second place for the exit code to
					// be wrong. Silent because the command has already written
					// whatever it had to say, and a second message would either
					// duplicate it or, in JSON mode, put a second document into
					// a stream something is parsing.
					return &silentError{code: aferrors.ExitCode(code)}
				}
				return nil
			},
		})
	}
}
