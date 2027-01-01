package env

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/load"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/migratelive"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// liveSettle is how long the pages are asked before the migration, to see what is usual,
// and how long after it. A page that keeps failing then does not work with the new schema.
const liveSettle = 5 * time.Second

// LiveOptions are the parts of the run that the caller decides.
type LiveOptions struct {
	// Against is the commit of the release that runs today. Empty uses the manifest.
	Against string
	// Routes are pages to ask instead of the ones the manifest names.
	Routes []string
	// settle is liveSettle, but for the tests.
	settle time.Duration
}

// RunInsightsLive runs the previous release on a copy of its own, asks its pages all the
// time, and applies this branch's migrations meanwhile.
//
// It is the rolling deploy check with visitors in it, and uses that check's release. An
// error is one of the caller, or a run that was stopped. Everything else that kept it from
// measuring is a result without an answer, with the reason.
func (o *Orchestrator) RunInsightsLive(ctx context.Context, opts LiveOptions) (migratelive.Result, error) {
	s, err := o.open(ctx, "af insights live")
	if err != nil {
		return migratelive.Result{}, err
	}
	defer s.close()
	r := o.live(ctx, s, opts)
	if err := ctx.Err(); err != nil {
		return migratelive.Result{}, err
	}
	r.Decide()
	// A password can be the word that a program looks for here.
	status := redact.Field{Of: reflect.TypeFor[migratelive.Result](), Name: "Status"}
	return redact.Copy(r, o.hide, map[redact.Field]bool{status: true}), nil
}

func (o *Orchestrator) live(ctx context.Context, s *session, opts LiveOptions) migratelive.Result {
	without := func(format string, args ...any) migratelive.Result {
		return migratelive.Result{Reasons: []string{fmt.Sprintf(format, args...)}}
	}

	golden, why, err := o.verifiedGolden(ctx, s)
	if err != nil {
		return without("The database copy could not be read: %s.", stop(err.Error()))
	}
	if golden.ID == "" {
		return without("There is no database copy to start from: %s. Run af up first.", why)
	}

	against := opts.Against
	if against == "" {
		against = insights.Configure(o.opts.Manifest.Insights).Rolling.Against
	}
	ref, how, err := o.previousCommit(against)
	if err != nil {
		// A migration that is not committed yet is new too, and this commit does not have it.
		if ref = o.previousRef(against); ref == "" {
			return without("The release that runs today was not found: %s.", stop(err.Error()))
		}
		how = "this commit without your changes"
	}
	tree, cleanup, err := o.exportCommit(ref)
	if cleanup != nil {
		defer cleanup()
	}
	if err != nil {
		return without("The release that runs today was not found: %s.", stop(err.Error()))
	}
	m, err := manifest.Load(filepath.Join(tree, manifest.FileName))
	if err != nil {
		return without("The antifailure.yaml of %s could not be read: %s.", shortSHA(ref), stop(err.Error()))
	}

	set, old := insights.Locate(os.DirFS(o.opts.Root), o.opts.Manifest), insights.Locate(os.DirFS(tree), m)
	// Both have to pick the same files on the copy, and a script of the project decides that.
	base := o.migrationsAt(ctx, set, ref)
	set, old = set.OnBase(base), old.OnBase(base)
	files, unlisted := o.changedFiles(ctx)
	if done := nothingNew(set, old, files, unlisted); done != nil {
		return *done
	}

	o.progress("building the release that runs today, " + shortSHA(ref))
	specs, err := o.buildPreviousRelease(ctx, s, tree, m, nil)
	if err != nil {
		return without("The release that runs today, %s, could not be built: %s.", shortSHA(ref), stop(err.Error()))
	}
	up, release, err := o.bringUpPreviousRelease(ctx, s, previousRelease{
		// af down looks for this name, so that a run that was killed leaves nothing for good.
		envID: o.envID + rollingSuffix, tree: tree, manifest: m, golden: golden.ID,
		specs: specs, set: old, visitors: true,
	})
	if release != nil {
		defer release()
	}
	if err != nil {
		return without("The release that runs today did not start on the copy: %s.", stop(withoutRows(err)))
	}

	prev := o.previousOrchestrator(up.envID, tree, m)
	pages, left := livePages(prev, opts.Routes)
	o.progress("opening the pages")
	keep, unfit, names := migratelive.Choose(ctx, up.url, pages, prev.barred)
	left = append(left, unfit...)
	// They are open now. The deploy check would open the start pages again, with those that
	// may not be opened.
	up.workflows = nil

	var seen migratelive.Measured
	var ran []insights.Migration
	var broke error
	var applied map[string]bool
	undo, moved := "", false
	stopped := o.migrateUnder(ctx, s, up, rollingInputs{
		Set: set,
		// Nothing was rehearsed, so there is no list of what the tool has to record. Whether
		// it recorded anything is asked under the traffic.
		Rehearsal: &insights.Rehearsal{Tool: set.Tool, Recorded: map[string]bool{}, Unmoved: true},
		Around: func(apply func() ([]insights.Migration, error)) ([]insights.Migration, error) {
			applied, undo = undoDoubt(ctx, set, up.direct)
			seen, moved, broke = o.underTraffic(ctx, up, set.Tool, keep, cmp.Or(opts.settle, liveSettle),
				func() ([]insights.Migration, error) {
					var err error
					ran, err = apply()
					return ran, err
				})
			return ran, broke
		},
	})

	if seen.To.IsZero() {
		// It never came to the migration.
		if broke != nil {
			return without("The database copy could not be watched: %s.", stop(broke.Error()))
		}
		return without("The migration was not started: %s.", stop(stopped.Reason))
	}
	insights.Place(os.DirFS(o.opts.Root), seen.Locks.Waits, files)
	seen.Rename(names)
	seen.Limit = time.Duration(report.Configure(o.opts.Manifest.Policy).LockFailMS * float64(time.Millisecond))
	r := migratelive.Judge(seen)
	r.Unknown = append(r.Unknown, left...)
	r.Release, r.Copy = shortSHA(ref)+", "+how, golden.ID
	for _, one := range ran {
		r.Applied = append(r.Applied, one.Name)
	}
	doubt := func(format string, args ...any) { r.Reasons = append(r.Reasons, fmt.Sprintf(format, args...)) }

	if undo != "" {
		doubt("%s.", undo)
	}

	fault := false
	if broke != nil {
		fault, _ = insights.MigrationStopped(broke)
	}
	switch {
	case fault:
		r.Migration = withoutRows(broke)
		return r
	case broke != nil:
		doubt("The migration could not be run to its end: %s.", stop(withoutRows(broke)))
	case !set.SQLAvailable() && !moved && seen.Locks.Unclaimed > 0:
		return without("The schema changed while the migration command ran, and nobody can tell if the command did it or the application.")
	case set.SQLAvailable() && len(ran) == 0, !set.SQLAvailable() && !moved:
		// The files are new and the copy has them already, or the command did nothing.
		return without("None of the new migrations ran, because %s says that it has them already.",
			map[bool]string{true: "the database copy", false: "the migration command"}[set.SQLAvailable()])
	case stopped != nil:
		doubt("%s.", stop(stopped.Reason))
	}
	if other := notRun(set, files, ran, applied); len(other) > 0 {
		doubt("These migrations of this change did not run: %s.", strings.Join(other, ", "))
	}
	if unlisted != "" {
		doubt("%s", unlisted)
	}
	if prov, err := o.provenanceOf(); err != nil || !prov.fullSource(golden) {
		doubt("The database copy does not hold all rows of production. A migration that is quick here can take much longer there.")
	}
	for _, route := range opts.Routes {
		page, _ := migratelive.Usable(route)
		for _, p := range r.Unknown {
			if p.Path == route || p.Path == page {
				doubt("You asked for %s, and it could not be judged: %s.", p.Path, p.Why)
			}
		}
	}
	return r
}

// withoutRows is the text of an error for the report. What the database said about a
// migration can quote a row, and this goes on a screen or into a file that is passed on.
func withoutRows(err error) string {
	var failed *notAppliedError
	if !errors.As(err, &failed) {
		return err.Error()
	}
	fault, cause := insights.MigrationStopped(failed.cause)
	switch {
	case cause != "":
		return cause
	case !fault:
		return failed.cause.Error() // nothing of the migration ran, so it says nothing of a row
	}
	return strings.ReplaceAll(report.SharedMigrationError(failed.cause.Error()), report.SeeError,
		"Run af insights on your own computer to see what the database said.")
}

// stop is a text without the full stop at its end, for a sentence that adds one.
func stop(s string) string { return strings.TrimRight(strings.TrimSpace(s), ".") }

// nothingNew is the answer when this change has no migration that the running release
// lacks. A second tool's migration, or one that nobody recognises, is a reason to say that
// nobody knows, and not that there is nothing.
func nothingNew(set, old insights.MigrationSet, files []string, unlisted string) *migratelive.Result {
	if set.SQLAvailable() {
		fresh := slices.ContainsFunc(set.Migrations, func(m insights.Migration) bool {
			return !slices.ContainsFunc(old.Migrations, func(o insights.Migration) bool {
				return o.Version == m.Version && o.Name == m.Name && o.SQL == m.SQL
			})
		})
		if fresh {
			return nil
		}
	} else if set.Tool != insights.ToolNone {
		return nil // only its own command knows
	}
	switch other := notRun(set, files, nil, nil); {
	case len(other) > 0:
		return &migratelive.Result{Reasons: []string{"This change has migrations that Antifailure cannot run: " + strings.Join(other, ", ") + "."}}
	case set.UndoBrought(files) != "":
		return &migratelive.Result{Reasons: []string{capital(set.UndoBrought(files)) + "."}}
	case insights.TouchesMigrationCode(files):
		return &migratelive.Result{Reasons: []string{"This change touches migration code, and no migration was found that Antifailure can run."}}
	case unlisted != "":
		return &migratelive.Result{Reasons: []string{unlisted}}
	}
	return &migratelive.Result{Status: migratelive.Nothing,
		Answer: "This change brings no migration that the release of today does not have."}
}

// undoDoubt reads the history on the copy, and says whether a deploy may run another part of
// the files than this run does. Without a history, or when it cannot be read, all of them run.
func undoDoubt(ctx context.Context, set insights.MigrationSet, url secrets.Value) (map[string]bool, string) {
	if !set.SQLAvailable() {
		return nil, ""
	}
	conn, err := connectCopy(ctx, url.Reveal(), "the database copy used to test the previous release")
	if err != nil {
		return nil, capital(set.UndoDoubt(set.Pending(nil), nil))
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	applied, err := set.Applied(ctx, conn)
	if err != nil {
		applied = nil
	}
	return applied, capital(set.UndoDoubt(set.Pending(applied), applied))
}

// capital begins a sentence with a note.
func capital(note string) string {
	if note == "" {
		return ""
	}
	return strings.ToUpper(note[:1]) + note[1:]
}

// notRun are the migration files of this change that did not run. A command decides for
// itself what it runs, so nothing is known about its files.
func notRun(set insights.MigrationSet, files []string, ran []insights.Migration, applied map[string]bool) []string {
	if !set.SQLAvailable() && set.Tool != insights.ToolNone {
		return nil
	}
	return set.NotRun(files, ran, applied)
}

// barred reports whether the manifest says that a load run may not open this page. What a
// GET of it does then, such as signing somebody out, is not wanted here either.
func (o *Orchestrator) barred(page string) bool {
	_, unsafe := o.SafeRoutes()
	path, _, _ := strings.Cut(page, "?")
	_, refused := load.Shape{Routes: []load.Route{{Method: http.MethodGet, Path: path}}}.Safe([]string{"GET /**"}, unsafe)
	return len(refused) > 0
}

// livePages are the pages to ask, and the ones that cannot be asked.
func livePages(prev *Orchestrator, asked []string) (pages []string, left []migratelive.Page) {
	add := func(route string) {
		page, why := migratelive.Usable(route)
		if why != "" {
			left = append(left, migratelive.Page{Path: route, Why: why})
		} else if !slices.Contains(pages, page) {
			pages = append(pages, page)
		}
	}
	for _, route := range asked {
		add(route)
	}
	if len(asked) > 0 {
		return pages, left
	}
	start := func(route string) {
		if prev.barred(route) {
			left = append(left, migratelive.Page{Path: route, Why: migratelive.Barred})
			return
		}
		add(route)
	}
	for _, w := range prev.opts.Manifest.Workflows {
		if w.StartPath != "" && (w.Surface == "" || w.Surface == schema.SurfaceWeb) {
			start(w.StartPath)
		}
	}
	// Without a load block this is the first page. An access log that is not in the
	// repository leaves the pages above.
	if routes, err := prev.SendableRoutes(); err == nil {
		for _, r := range routes {
			if r.Method == http.MethodGet {
				add(r.Path)
			}
		}
	}
	if len(pages) == 0 && len(left) == 0 {
		start("/")
	}
	return pages, left
}

// underTraffic asks the pages, applies the migrations after a while, and asks on until some
// time after them. moved says that the project's own command changed something.
//
// seen.To is only set when the migrations were started.
func (o *Orchestrator) underTraffic(
	ctx context.Context, up *stagedRelease, tool insights.Tool, pages []string, settle time.Duration,
	apply func() ([]insights.Migration, error),
) (seen migratelive.Measured, moved bool, err error) {
	seen.Pages = pages
	conns := make([]*pgx.Conn, 2)
	for i := range conns {
		// Its own connections, because the one that runs a statement cannot look meanwhile.
		if conns[i], err = connectCopy(ctx, up.direct.Reveal(), "the database copy used to test migrations"); err != nil {
			return seen, false, err
		}
		defer func() { _ = conns[i].Close(context.WithoutCancel(ctx)) }()
	}
	conn, watch := conns[0], conns[1]

	earlier, err := insights.WatchLive(ctx, conn, watch, false)
	if err != nil {
		return seen, false, err
	}
	o.progress(fmt.Sprintf("asking %d page(s) for %.0f seconds before the migration", len(pages), settle.Seconds()))
	// The requests end with the run and not with the time limit of the migration.
	traffic := migratelive.Start(ctx, up.url, pages)
	pause(ctx, settle)
	seen.Before = earlier.Finish(ctx, nil)
	before := insights.Recorded(ctx, conn, tool)

	watching, err := insights.WatchLive(ctx, conn, watch, true)
	if err != nil {
		traffic.Stop()
		return seen, false, err
	}
	o.progress("applying the migration while the pages are asked")
	seen.From = time.Now()
	ran, err := apply()
	seen.To = time.Now()
	seen.Stopped = err != nil
	seen.Locks = watching.Finish(context.WithoutCancel(ctx), ran)
	if err == nil {
		o.progress(fmt.Sprintf("the migration took %s. Asking for %.0f seconds more", seen.To.Sub(seen.From).Round(time.Millisecond), settle.Seconds()))
		pause(ctx, settle)
	}
	seen.Answers = traffic.Stop()
	after := insights.Recorded(ctx, conn, tool)
	if before != nil || after != nil {
		// The tool's own list says what it did, whatever else changed meanwhile.
		moved = after != nil && !maps.Equal(before, after)
	} else {
		// A server that may not be asked leaves it open. The command ended well then, and
		// there is no sign that it did nothing.
		moved = seen.Locks.Commands > 0 || !seen.Locks.Counted
	}
	return seen, moved, err
}

func pause(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
