package env

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/coverage"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/projectgit"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// inspectApps inspects each web service the change can reach, one after the other,
// because they share one database and an inspection stops it.
//
// Only the inspection chooses. The workflows, the explorations and the load run at
// the first web service in the candidate and in the base alike, so what they ask of
// the outside world is still compared like with like. The base is never inspected,
// and what an inspection asks for is read after that comparison is made.
func (o *Orchestrator) inspectApps(
	ctx context.Context, inspect func(ctx context.Context, service string, routes []coverage.Route, services int) (*uiinspect.Report, error),
	askBefore func(ctx context.Context, service string, routes []coverage.Route, rep *uiinspect.Report, blocking []int),
	askRefused func(ctx context.Context, service string, routes []coverage.Route, rep *uiinspect.Report, taken []int),
) (*uiinspect.Report, []report.Finding, error) {
	inv := coverage.Enumerate(o.opts.Root, o.opts.Manifest, coverage.DefaultDetectors()...)
	files, read := o.changedPaths(ctx, len(o.opts.Manifest.Services) > 1)
	apps := uiinspect.Apps(o.opts.Root, o.opts.Manifest, inv, files, read)
	if len(apps) == 0 {
		apps = []uiinspect.App{{Open: true}}
	}
	type inspected struct {
		service string
		routes  []coverage.Route
		rep     *uiinspect.Report
		err     error
	}
	var all []inspected
	var reps []*uiinspect.Report
	var findings []report.Finding
	var errs []error
	var closed []string
	services := 0
	for _, app := range apps {
		if app.Open {
			services++
		}
	}
	policy := report.Configure(o.opts.Manifest.Policy)
	for _, app := range apps {
		if !app.Open {
			closed = append(closed, fmt.Sprintf("The pages of %s were not opened: %s.", app.Service, app.Why))
			continue
		}
		if app.Why == "" {
			o.progress("mapping every flow from the change outward")
		} else {
			o.progress(fmt.Sprintf("mapping every flow of %s from the change outward, because %s", app.Service, app.Why))
		}
		// The first one keeps its reports without a name, as in every project that has
		// no other.
		service := app.Service
		if service == inv.Opened {
			service = ""
		}
		rep, err := inspect(ctx, service, inv.RoutesOf(app.Service), services)
		if rep != nil && rep.Verdict == "skipped" && app.Unlisted && len(rep.Findings) == 0 {
			closed = append(closed, fmt.Sprintf("The pages of %s were not opened: %s.", app.Service, uiinspect.AnswersData))
			continue
		}
		if rep != nil {
			rep.Service = service
		}
		// Once, here, so that a terminal, a pull request and an agent asking over
		// MCP are all handed the same clean words.
		rep.Redact(o.hide)
		// Only what would fail the check is worth asking the target branch about.
		if blocking := uiinspect.Blocking(rep, o.opts.Manifest.UI, policy); len(blocking) > 0 && askBefore != nil {
			askBefore(ctx, service, inv.RoutesOf(app.Service), rep, blocking)
		}
		all = append(all, inspected{service, inv.RoutesOf(app.Service), rep, err})
	}
	// After the questions of every service, so that nothing here can cost one of them its
	// answer.
	if askRefused != nil {
		asking, done, ok := refusedContext(ctx)
		for _, a := range all {
			if taken := uiinspect.Takable(a.rep, o.opts.Manifest.UI, policy); ok && len(taken) > 0 {
				askRefused(asking, a.service, a.routes, a.rep, taken)
			}
		}
		done()
	}
	for _, a := range all {
		found := uiinspect.Findings(a.rep, o.opts.Manifest.UI, policy)
		for i := range found {
			found[i].Title = uiinspect.TitleIn(a.service, found[i].Title)
		}
		err := a.err
		if a.service != "" && err != nil {
			err = fmt.Errorf("%s: %w", a.service, err)
		}
		reps, findings, errs = append(reps, a.rep), append(findings, found...), append(errs, err)
	}
	joined := uiinspect.Join(reps)
	if joined != nil {
		joined.NotOpened = closed
	}
	return joined, findings, errors.Join(errs...)
}

// changedPaths is every path of the change, with where a renamed file came from. read is
// false when it could not be read or is empty.
//
// The names are asked of git by themselves. Taken out of a diff, a name can come out
// wrong when it holds the text that separates two names, and a wrong name belongs to no
// application.
func (o *Orchestrator) changedPaths(ctx context.Context, wanted bool) (paths []string, read bool) {
	if !wanted {
		return nil, false
	}
	base, err := change.ResolveBase(ctx, o.opts.Root, os.Getenv)
	if err != nil {
		return nil, false
	}
	git := func(args ...string) (string, error) {
		out, err := projectgit.Output(ctx, o.opts.Root, args...)
		return string(out), err
	}
	names, err := git("diff", "--name-only", "-z", "--no-renames", "--no-relative", "--ignore-submodules=none", base+"...HEAD")
	if err != nil {
		return nil, false
	}
	// git names files from the top of the repository, and the manifest from its own
	// folder, which can lie below that.
	prefix, err := git("rev-parse", "--show-prefix")
	if err != nil {
		return nil, false
	}
	prefix = strings.TrimSuffix(prefix, "\n")
	for _, p := range strings.Split(names, "\x00") {
		if p == "" {
			continue
		}
		if in, ok := strings.CutPrefix(p, prefix); ok {
			paths = append(paths, in)
		} else {
			paths = append(paths, strings.Repeat("../", strings.Count(prefix, "/"))+p)
		}
	}
	return paths, len(paths) > 0
}

// whereToInspect is the address of a web service, and which personas sign in there.
//
// The first service, which has no name here, takes them all, as it always did. For
// another one a persona is kept only when its sign in page is a page of that service.
// An account of one application is no account of another, and signing in where there is
// no such page ends the inspection before it began.
func whereToInspect(
	status *Result, service string, routes []coverage.Route,
) (address string, signIn func([]personaDoc) []personaDoc, err error) {
	if service == "" {
		if status.URL == "" {
			return "", nil, aferrors.Coded(aferrors.AFAGT001,
				"detail", "nothing is running for this branch; bring it up with 'af up' first")
		}
		return status.URL, func(all []personaDoc) []personaDoc { return all }, nil
	}
	if address = (provider.Env{Services: status.Services}).URLOf(service); address == "" {
		return "", nil, aferrors.Coded(aferrors.AFAGT001, "detail", service+" has no address, so it could not be opened")
	}
	return address, func(all []personaDoc) []personaDoc {
		return slices.DeleteFunc(slices.Clone(all), func(p personaDoc) bool {
			return p.SignInPath == "" || len(coverage.Match(routes, "GET", p.SignInPath)) == 0
		})
	}, nil
}
