package env

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/build"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
)

// The inspection of the interface, in an environment of its own.
//
// It submits every form, fails requests and stops the database, so in the
// candidate's environment it had to come after everything that measures one:
// two hundred seconds on this repository, with the rest of the run finished and
// waiting. Nothing it does needs the candidate's own rows or containers. It
// needs an environment made from the same commit, the same manifest and the same
// golden, and this makes one.

// interfaceSuffix names the environment, so `af down --branch` can address it
// by hand after an interrupted teardown.
const interfaceSuffix = " (interface)"

// InterfaceTwinOptions are what the second environment is made with.
type InterfaceTwinOptions struct {
	// Golden is the candidate's, so both hold the same rows.
	Golden     string
	RunnerPath string
	// TTL bounds the environment for the reaper, as it does the candidate.
	TTL time.Duration
}

// InterfaceTwin is what the inspection found.
type InterfaceTwin struct {
	// Report is nil when there was no interface to inspect.
	Report   *uiinspect.Report
	Findings []report.Finding
	// Err is the inspection's own failure, in an environment that did come up.
	Err error
	// Decisions is what was asked of the network meanwhile. It belongs in the
	// run's account: a call only an unusual form makes is made here and nowhere
	// else. DecisionsErr says it could not be read, which is not "none".
	Decisions    []local.Decision
	DecisionsErr error
	// Leftover is what teardown did not remove, one line each and empty when
	// everything went. Finish is the command that removes it.
	Leftover []Leftover
	Finish   string
}

// Leftover is one thing that a teardown did not remove.
type Leftover = uiinspect.Leftover

// leftBehind is what a teardown did not remove. A teardown can return no error
// and still hold resources whose provider did not answer, and reading only the
// error called those gone.
func leftBehind(td *Teardown, err error) []Leftover {
	var left []Leftover
	if err != nil {
		left = append(left, Leftover{Line: err.Error()})
	}
	if td != nil {
		for _, p := range td.Pending {
			left = append(left, Leftover{Line: fmt.Sprintf("%s %s: %s", p.Kind, p.ID, p.Reason), Unproven: p.Unproven})
		}
	}
	return left
}

// plainBranch is a name no shell and no Markdown reads anything into. The first form
// is what codehost makes of a pull request's number.
var plainBranch = regexp.MustCompile(`^(?:pr:[0-9]+|[A-Za-z0-9][A-Za-z0-9._/+-]*)$`)

// finishTeardown says how to take this environment down by hand. The command is
// spelled out only for a plain branch name. Whoever opened a pull request chose
// the name, the report is rendered as Markdown before anybody copies from it,
// and quoting that survives a shell does not have to survive that. For any other
// name the environment is given by the identifier made for it here.
func (o *Orchestrator) finishTeardown(suffix string) string {
	if plainBranch.MatchString(strings.TrimSuffix(o.opts.Branch, suffix)) {
		return "af down --branch '" + o.opts.Branch + "'"
	}
	return "af down --branch, with the branch 'af env list' shows for " + o.envID
}

// interfaceOrchestrator is this orchestrator with a second environment.
func (o *Orchestrator) interfaceOrchestrator(golden string) (*Orchestrator, error) {
	opts := o.opts
	opts.Branch, opts.envID = o.opts.Branch+interfaceSuffix, ""
	opts.PinGolden = golden
	opts.Progress = func(line string) { o.progress("interface: " + line) }
	opts.Getenv = cacheReadOnly(opts.Getenv)
	side, err := New(opts)
	if err != nil {
		return nil, err
	}
	side.change, side.seeds, side.seen = o.change, o.seeds, o.seen
	return side, nil
}

// cacheReadOnly is this environment with an image cache that is read and never
// written. The candidate's build has just written it from these same files, the
// base twin may be writing it now, and a directory two builds export to at once
// keeps neither.
func cacheReadOnly(getenv func(string) string) func(string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	return func(key string) string {
		if key == build.EnvCacheTo {
			return ""
		}
		return getenv(key)
	}
}

// InterfaceTwin brings the second environment up, inspects the interface in it
// and takes it down again. An error means the inspection never began, so the
// caller can still do it in the candidate's environment. It answers nil when
// there is nothing to inspect, and then nothing is built.
func (o *Orchestrator) InterfaceTwin(ctx context.Context, opts InterfaceTwinOptions) (twin *InterfaceTwin, rerr error) {
	if opts.Golden == "" && o.opts.Manifest.HasPostgres() {
		return nil, errors.New("the interface needs the candidate's golden to branch from, and none was given")
	}
	if inspect, _ := o.inspects(TestOptions{}); !inspect {
		return nil, nil
	}
	side, err := o.interfaceOrchestrator(opts.Golden)
	if err != nil {
		return nil, err
	}
	side.MarkEphemeral(opts.TTL)
	twin = &InterfaceTwin{Finish: side.finishTeardown(interfaceSuffix)}
	up, upErr := side.Up(ctx)
	// Before the error is looked at, because an Up that failed leaves things
	// behind and those are the ones to remove.
	defer func() {
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
		defer cancel()
		td, downErr := side.Down(c)
		twin.Leftover = leftBehind(td, downErr)
	}()
	if upErr != nil {
		return twin, fmt.Errorf("the environment for the interface did not come up: %w", upErr)
	}
	if up.URL == "" {
		return twin, errors.New("the environment for the interface came up with no URL")
	}
	twin.Report, twin.Findings, twin.Err = side.InspectInterface(ctx, TestOptions{RunnerPath: opts.RunnerPath})
	twin.Decisions, twin.DecisionsErr = side.Decisions(ctx, -1)
	// The report is the candidate's, and this browser was driven for it.
	o.browser.adopt(&side.browser)
	return twin, nil
}
