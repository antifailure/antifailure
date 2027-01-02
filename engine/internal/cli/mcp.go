package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/antifailure/antifailure/engine/internal/detect"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/mcp"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// newMCPCommand serves the rehearsal tools to a model over the Model Context
// Protocol.
//
// It is started by an MCP client rather than typed by a person, and it speaks
// on standard input and output, so it is the one command in this program whose
// output is not for a human at all. Everything the rest of the CLI would print
// goes to standard error here, including the progress lines the engine emits
// while an environment comes up: a single line of prose on standard output
// corrupts the session, and the client reports it as a parse error somewhere
// unrelated.
func newMCPCommand(env *Env) *cobra.Command {
	tools := toolsDefault
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Let your coding agent test its own changes, over MCP",
		Long: strings.TrimSpace(`
Starts an MCP server for this repository on standard input and output. Your coding
agent starts it. You do not run it yourself.

The agent picks what to test. It cannot turn off replacing personal details, open
the network, lower a limit or choose a database. Results use the same rules as
'af ci'.

The server only works on the checkout it starts in. A call that names another
project is refused. Progress, warnings and errors go to standard error.

https://antifailure.dev/docs/reference/mcp shows how to set up each client. There
is no hosted MCP URL. A browser client needs an authenticated Streamable HTTP
bridge that you run yourself.
`),
		Args: cobra.NoArgs,
		// The protocol owns standard output, so cobra must not write a usage
		// block onto it when something fails. Errors reach standard error
		// through the root command's own handling.
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if tools != toolsDefault && tools != toolsAll {
				return &usageError{err: fmt.Errorf("af mcp: --tools takes %s or %s, and got %q", toolsDefault, toolsAll, tools)}
			}
			return mcp.Serve(cmd.Context(), mcpConfig(env, tools == toolsAll))
		},
	}
	cmd.Flags().StringVar(&tools, "tools", toolsDefault,
		"Which tools to list at first: default, or all for a client that never shows the tools find_tools opens")
	return cmd
}

// mcpConfig is everything the server gets from this package. A test holds that none
// of the functions is left out, because the server then only refuses.
func mcpConfig(env *Env, allTools bool) mcp.Config {
	return mcp.Config{
		SignedInControlPlane: func() (string, string) { return signedInControlPlane(env) },
		WorkDir:              env.WorkDir,
		In:                   env.Stdin,
		Out:                  os.Stdout,
		Log:                  os.Stderr,
		Clock:                env.Clock,
		Getenv:               env.Getenv,
		Version:              Version,
		// The two machine checks are handed in rather than called from
		// inside the server, because they live here and this package
		// imports that one. Reimplementing either over there would
		// give two instruments that can disagree about the same
		// machine, which is the failure this repository keeps finding
		// in its own gates. Left nil, the tool reports NOT CHECKED
		// rather than a pass.
		Diagnose:    func(ctx context.Context) (mcp.Diagnosis, error) { return diagnose(ctx, env) },
		RunnerReady: func(ctx context.Context) (mcp.RunnerReadiness, error) { return runnerReady(ctx, env) },
		// The same in-place update af update performs, so a tool call
		// and the command cannot install different things. Handed in
		// because the swap lives here and this package imports that
		// one. Left nil, the tool reports a refusal, never a pass.
		Upgrade:   upgradeInPlace,
		JudgeLoad: judgeLoadForAgent,
		CheckChange: func(ctx context.Context, opts mcp.CheckOptions) (report.Run, error) {
			return checkForAgent(ctx, env, opts)
		},
		SetUp: func(ctx context.Context, answers map[string]string) (mcp.SetUpOutcome, error) {
			return setUpForAgent(ctx, env, answers)
		},
		RefuseFork: func() error {
			if fork := forkGate(env); fork.Refused {
				return refuseFork(fork)
			}
			return nil
		},
		AllTools: allTools,
	}
}

// The two values of --tools.
const (
	toolsDefault = "default"
	toolsAll     = "all"
)

// setUpForAgent is af init for the MCP server, so that both write the same file.
//
// Its output goes nowhere, because standard output carries the protocol. It
// returns names only. The draft never asks this shell for the value of a
// variable, and forAgent keeps it from opening the production database.
func setUpForAgent(ctx context.Context, env *Env, answers map[string]string) (mcp.SetUpOutcome, error) {
	quiet := *env
	quiet.Out = NewOutput(io.Discard, io.Discard)
	quiet.Stdin = strings.NewReader("")
	var out initOutcome
	err := runInit(ctx, &quiet, initOptions{
		nonInteractive: true, quiet: true, forAgent: true, answers: answers, outcome: &out,
	})
	if err != nil {
		return mcp.SetUpOutcome{}, askedByInit(err)
	}
	set := mcp.SetUpOutcome{
		Project: out.Res.Draft.Name, Services: out.Report.Services, Outside: out.Report.EgressRules,
		Assumed: out.Assumed, Partial: out.Report.Partial, Database: !out.Res.Draft.ChecksOnly(),
	}
	for _, path := range out.Report.Written {
		set.Written = append(set.Written, short(env.WorkDir, path))
	}
	if out.Report.IgnoreChanged {
		set.Written = append(set.Written, ".gitignore")
	}
	for _, l := range out.Report.LeftOut {
		name := l.Dir
		if name == "" {
			name = l.Name
		}
		set.LeftOut = append(set.LeftOut, mcp.SetUpLeftOut{Name: name, Why: l.Why})
	}
	for _, w := range out.Report.Withheld {
		name := w.Service
		if name == "" {
			name = w.File
		}
		set.LeftOut = append(set.LeftOut, mcp.SetUpLeftOut{Name: name,
			Why: "the name of its image holds what looks like a login or a key"})
	}
	for _, c := range out.Res.Draft.Checks {
		set.Checks = append(set.Checks, c.Name)
	}
	for _, d := range out.Report.Env {
		if d.Class == detect.EnvClassUnset {
			set.Variables = append(set.Variables, d.Name)
		}
	}
	return set, nil
}

// diagnose runs the machine checks for the MCP server.
//
// The same RunDoctor af doctor and af support bundle call, so a tool call and
// a terminal cannot disagree about whether this machine can run anything.
func diagnose(ctx context.Context, env *Env) (mcp.Diagnosis, error) {
	report := RunDoctor(ctx, env, systemProber{getenv: env.Getenv})
	out := mcp.Diagnosis{OK: report.OK, Platform: report.Platform}
	for _, c := range report.Checks {
		out.Checks = append(out.Checks, mcp.DiagnosticCheck{
			Name: c.Name, Status: string(c.Status),
			Detail: c.Detail, Remediation: c.Remediation,
		})
	}
	return out, nil
}

// upgradeInPlace applies, or with check only reports, the newest published
// build for the MCP upgrade tool.
//
// It is the same performUpdate af update runs, wired to the same release
// metadata and download endpoints with the same two minute budget, so a tool
// call and the command cannot install different things. The current version is
// this build's Version; the latest and the applied flag come back from the
// swap. On check it looks and changes nothing; otherwise it installs the
// release when it is newer than the installed one.
func upgradeInPlace(ctx context.Context, check bool) (mcp.UpgradeOutcome, error) {
	executable, err := os.Executable()
	if err != nil {
		return mcp.UpgradeOutcome{}, err
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		return mcp.UpgradeOutcome{}, err
	}
	result, err := performUpdate(ctx, executable, "", Version, runtime.GOOS, runtime.GOARCH,
		latestReleaseURL, "https://github.com/antifailure/antifailure/releases/download",
		releaseHTTPClient(2*time.Minute), check)
	if err != nil {
		return mcp.UpgradeOutcome{}, err
	}
	return mcp.UpgradeOutcome{
		Current: Version,
		Latest:  result.Version,
		Applied: result.Applied,
		Path:    result.InstalledPath,
	}, nil
}

// runnerReady inspects the browser agent runner for the MCP server.
//
// The same checks and the same three way verdict af runner check reports,
// including the runners it went past, because a report about a directory the
// reader did not mean is how this check came to say a runner was ready while
// the run took a different copy.
func runnerReady(ctx context.Context, env *Env) (mcp.RunnerReadiness, error) {
	target, passedOver, err := runnerToCheck(env.WorkDir)
	if err != nil {
		return mcp.RunnerReadiness{}, err
	}
	results := append(passedOverChecks(passedOver), checkRunner(ctx, target)...)

	out := mcp.RunnerReadiness{
		Verdict:    string(runnerVerdict(results)),
		Path:       target,
		Unanswered: unanswered(results),
	}
	for _, r := range results {
		if r.label == "node" && r.symbol != SymbolFail {
			out.Node = strings.SplitN(r.detail, ",", 2)[0]
		}
		out.Checks = append(out.Checks, mcp.DiagnosticCheck{
			Name: r.label, Status: r.symbol, Detail: r.detail, Remediation: r.remedy,
		})
	}
	return out, nil
}

// askedByInit turns the refusal for an unanswered question into the question. Any
// other error comes back as it is.
func askedByInit(err error) error {
	var coded *aferrors.Error
	if !aferrors.As(err, &coded) || coded.Code() != aferrors.AFDET004 {
		return err
	}
	q := &mcp.SetUpQuestion{ID: coded.Fields["id"]}
	if _, options, ok := strings.Cut(coded.Fields["question"], "(one of: "); ok {
		q.Options = strings.Split(strings.TrimSuffix(options, ")"), ", ")
	}
	return q
}
