package env

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/coverage"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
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
	ctx context.Context, inspect func(ctx context.Context, service string, routes []coverage.Route) (*uiinspect.Report, error),
) (*uiinspect.Report, []report.Finding, error) {
	inv := coverage.Enumerate(o.opts.Root, o.opts.Manifest, coverage.DefaultDetectors()...)
	files, read := o.changedPaths(ctx, len(o.opts.Manifest.Services) > 1)
	apps := uiinspect.Apps(o.opts.Root, o.opts.Manifest, inv, files, read)
	if len(apps) == 0 {
		apps = []uiinspect.App{{Open: true}}
	}
	var reps []*uiinspect.Report
	var findings []report.Finding
	var errs []error
	var closed []string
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
		rep, err := inspect(ctx, service, inv.RoutesOf(app.Service))
		if rep != nil {
			rep.Service = service
		}
		// Once, here, so that a terminal, a pull request and an agent asking over
		// MCP are all handed the same clean words.
		rep.Redact(o.opts.Redactor.String)
		found := uiinspect.Findings(rep, o.opts.Manifest.UI, policy)
		if service != "" {
			for i := range found {
				found[i].Title += " in " + service
			}
			if err != nil {
				err = fmt.Errorf("%s: %w", service, err)
			}
		}
		reps, findings, errs = append(reps, rep), append(findings, found...), append(errs, err)
	}
	joined := uiinspect.Join(reps)
	if joined != nil {
		joined.NotOpened = closed
	}
	return joined, findings, errors.Join(errs...)
}

// changedPaths is every path of the change, with where a renamed file came from. read
// is false when it could not be read, is empty or was cut short: a list with files
// missing cannot say that an application is not reached.
func (o *Orchestrator) changedPaths(ctx context.Context, wanted bool) (paths []string, read bool) {
	if !wanted {
		return nil, false
	}
	files, _, _, truncated, err := change.Read(ctx, change.Source{Root: o.opts.Root, Progress: o.progress})
	return pathsOf(files, truncated, err)
}

func pathsOf(files []change.File, truncated bool, err error) (paths []string, read bool) {
	if err != nil || truncated {
		return nil, false
	}
	for _, f := range files {
		paths = append(paths, f.Path)
		if f.OldPath != "" {
			paths = append(paths, f.OldPath)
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
