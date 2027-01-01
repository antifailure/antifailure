package env

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/airgap"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// How the rolling deploy check applies migrations, and what it may say about
// ones it did not apply.
//
// THE FAILURE. A Rails, Django, Alembic or Knex migration is code, so there is
// no list of SQL files for it. applyPending read that empty list as "nothing is
// pending" and went on. The previous release then ran on the OLD schema, passed,
// and the check said that it survives a schema it never met.
//
// For tools with a history, migrate under the running release so it keeps
// any columns it cached. For a command without one, test a rolling restart.

// A connection that never lets go of a table could hold the migration forever.
const migrateLimit = 10 * time.Minute

var errRollingCommand = errors.New("could not apply the change's migration command")

func (o *Orchestrator) applyRollingCommand(
	ctx context.Context, s *session, branch provider.Branch, direct secrets.Value, in *rollingInputs,
) error {
	ctx, cancel := context.WithTimeout(ctx, migrateLimit)
	defer cancel()
	applier, why, err := o.applierFor(ctx, s, in.Set, branch)
	if err != nil {
		return fmt.Errorf("%w: %w", errRollingCommand, err)
	}
	if applier == nil {
		return fmt.Errorf("%w: %s", errRollingCommand, why)
	}
	if err := insights.RepeatCommand(ctx, direct, applier, in.Statements); err != nil {
		return fmt.Errorf("%w: %w", errRollingCommand, notAppliedHere(err, InCI(o.getenv)))
	}
	return nil
}

// migrateUnder runs the pull request's migrations under the running previous
// release. Nil means that they are applied and the workflows can be driven.
// Anything else is the answer of the whole check.
func (o *Orchestrator) migrateUnder(
	ctx context.Context, s *session, up *stagedRelease, in rollingInputs,
) *insights.Rolling {
	blocked := func(why string) *insights.Rolling {
		return &insights.Rolling{Verdict: insights.RollingBlocked, Gap: insights.GapNotApplied, Reason: o.opts.Redactor.String(why)}
	}
	already := &insights.Rolling{Verdict: insights.RollingOff, Reason: "the previous release already " +
		"has every migration here, so there is no new schema for it to meet"}

	// A tool that is not read as SQL keeps its own list, and that list says
	// whether anything is left for the previous release to meet.
	var want map[string]bool
	if !in.Set.SQLAvailable() {
		if in.Rehearsal != nil {
			want = in.Rehearsal.Recorded
		}
		if want == nil {
			unseen := blocked(notApplied(in.Set) + ". " + noHistory(in.Set.Tool))
			unseen.Gap = insights.GapUnseen
			return unseen
		}
		have, err := recorded(ctx, up, in.Set.Tool)
		if err != nil {
			return blocked(err.Error())
		}
		// A history that did not move in the rehearsal either settles nothing: the
		// command changed something its tool does not write down.
		if have != nil && !in.Rehearsal.Unmoved && len(notRecorded(want, have)) == 0 {
			return already
		}
	}

	if !warm(ctx, up) {
		up.cold = "the previous release was not in use when the new migrations ran, because none of its " +
			"start pages opened. A break that only a running copy shows would be missed"
	}
	// The personas are signed in by now, and their sessions have to stay. So a table that
	// was emptied before keeps its rows, and what the migrations bring to light is emptied.
	// A row that they add to such a table can be anybody's.
	rules := up.rules
	rules.Ours = up.emptied.Names()
	before, err := o.emptySessionsBy(ctx, s, up.branch, rules, true)
	if err != nil {
		return blocked(err.Error())
	}
	c, cancel := context.WithTimeout(ctx, migrateLimit)
	defer cancel()
	apply := func() ([]insights.Migration, error) {
		return o.applyPending(c, s, in.Set, up.branch, up.direct, up.applied)
	}
	if in.Around != nil {
		plain := apply
		apply = func() ([]insights.Migration, error) { return in.Around(plain) }
	}
	applied, err := apply()
	if err != nil {
		return blocked("while the previous release was running, " + err.Error())
	}
	rules.Before = before.Ours
	after, err := o.emptySessionsBy(ctx, s, up.branch, rules, true)
	if err != nil {
		return blocked(err.Error())
	}
	if views := append(before.Views, after.Views...); len(views) > 0 {
		return blocked("while the previous release was running, a stored view was " + viewsNotCleaned(views))
	}
	for _, t := range after.Ours {
		if t.Added > 0 {
			return blocked(fmt.Sprintf("while the migrations ran, %d rows in %s were added or changed. They can be real people's sessions, "+
				"so the previous release was not used any further", t.Added, t.Table))
		}
	}
	if in.Set.SQLAvailable() {
		if len(applied) == 0 {
			return already
		}
		return nil
	}

	// The command ended well. That is not the same as having applied anything:
	// it can read another address, or end in `|| true`.
	have, err := recorded(ctx, up, in.Set.Tool)
	if err != nil {
		return blocked(err.Error())
	}
	if missing := notRecorded(want, have); len(missing) > 0 {
		return blocked(notApplied(in.Set) + ". The migrate command ended without an error, and " +
			toolName(in.Set.Tool) + " did not record " + strings.Join(missing, ", "))
	}
	return nil
}

// applyPending applies one release's pending migrations to a branch, and
// returns the files it ran. done is what this check already applied to the
// branch: replaying a file does not write to the tool's own history, so without
// it the same file would run twice.
//
// The same applier the rehearsal uses. A repository whose migrations are SQL has
// them replayed statement by statement. For one whose migrations are code, the
// project's own command runs in the image, and the tool decides what is pending.
func (o *Orchestrator) applyPending(
	ctx context.Context, s *session, set insights.MigrationSet,
	branch provider.Branch, url secrets.Value, done []insights.Migration,
) ([]insights.Migration, error) {
	if set.Tool == insights.ToolNone {
		// A release without migrations was deployed on the golden as it is.
		return nil, nil
	}
	applier, why, err := o.applierFor(ctx, s, set, branch)
	if err != nil {
		return nil, err
	}
	if applier == nil {
		return nil, fmt.Errorf("the migrations could not be applied: %s", why)
	}
	failed := func(err error) error { return notAppliedHere(err, InCI(o.getenv)) }
	if !set.SQLAvailable() {
		o.progress(fmt.Sprintf("running the %s migrate command on %s", toolName(set.Tool), branch.EnvID))
		if _, err := applier.Apply(ctx, url, nil); err != nil {
			return nil, failed(err)
		}
		return nil, nil
	}

	conn, err := connectCopy(ctx, url.Reveal(), "the database copy used to test the previous release")
	if err != nil {
		return nil, err
	}
	applied, aerr := set.Applied(ctx, conn)
	_ = conn.Close(context.WithoutCancel(ctx))
	if aerr != nil {
		// Every migration on disk is treated as pending, which is what the
		// rehearsal does with the same failure.
		applied = nil
	}
	pending := slices.DeleteFunc(slices.Clone(set.Pending(applied)), func(m insights.Migration) bool {
		return slices.ContainsFunc(done, func(d insights.Migration) bool { return d.Version == m.Version })
	})
	if len(pending) == 0 {
		return nil, nil
	}
	o.progress(fmt.Sprintf("applying %d migration(s) to %s", len(pending), branch.EnvID))
	if _, err := applier.Apply(ctx, url, pending); err != nil {
		return nil, failed(err)
	}
	return pending, nil
}

// notAppliedHere goes into the report and the pull request comment. Outside this
// computer it leaves out database words that can quote a row.
func notAppliedHere(err error, shared bool) error {
	said := err.Error()
	if shared {
		said = report.SharedMigrationError(said)
	}
	return &notAppliedError{said: report.NotApplied + said, cause: err}
}

// notAppliedError keeps the cause for a caller that asks whose fault it was. Its text is
// the only part that may be shown.
type notAppliedError struct {
	said  string
	cause error
}

func (e *notAppliedError) Error() string { return e.said }
func (e *notAppliedError) Unwrap() error { return e.cause }

// recorded is what the project's tool says is on the previous release's branch.
func recorded(ctx context.Context, up *stagedRelease, tool insights.Tool) (map[string]bool, error) {
	conn, err := connectCopy(ctx, up.direct.Reveal(), "the database copy used to test the previous release")
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	return insights.Recorded(ctx, conn, tool), nil
}

// notRecorded is what the rehearsal's copy has in the tool's history and this
// one does not, sorted.
//
// Alembic keeps only the newest revision, so an older one that is still there
// means the new one is not. It is covered by the same comparison, because the
// newest revision of the rehearsal is then the missing one.
func notRecorded(want, have map[string]bool) []string {
	var out []string
	for v := range want {
		if !have[v] {
			out = append(out, v)
		}
	}
	slices.Sort(out)
	return out
}

// warmRequests is how often each start page is opened before the migrations. A
// server with a few workers keeps the columns it read in each of them.
const warmRequests = 4

// warm opens the pages the workflows start on, so that the previous release has
// read its tables before they change. What it answers does not matter here: the
// workflows judge the release afterwards. It reports whether any page opened: an
// answer that is not a server error.
func warm(ctx context.Context, up *stagedRelease) (opened bool) {
	// The page may send a visitor to a sign in service. That is no page of the
	// release, so the redirect is not followed.
	client := airgap.SameOriginClient(airgap.SiteServiceProbe, 10*time.Second, 9)
	seen := map[string]bool{}
	for _, w := range up.workflows {
		page := strings.TrimSuffix(up.url, "/") + "/" + strings.TrimPrefix(w.StartPath, "/")
		if seen[page] {
			continue
		}
		seen[page] = true
		for range warmRequests {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, page, nil)
			if err != nil {
				break
			}
			res, err := client.Do(req)
			if err != nil {
				break
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<20))
			_ = res.Body.Close()
			opened = opened || res.StatusCode < http.StatusInternalServerError
		}
	}
	return opened
}

// notApplied says that a project's migrations never reached the copy.
func notApplied(set insights.MigrationSet) string {
	return "the new " + toolName(set.Tool) + " migrations were not applied to the copy the " +
		"previous release runs on, so nobody has seen it use the new tables and columns"
}

func noHistory(tool insights.Tool) string {
	return "The table " + toolName(tool) + " keeps its history in was not found"
}

// toolName is the tool as its own project writes it.
func toolName(t insights.Tool) string {
	switch t {
	case insights.ToolRails:
		return "Rails"
	case insights.ToolDjango:
		return "Django"
	case insights.ToolAlembic:
		return "Alembic"
	case insights.ToolKnex:
		return "Knex"
	case insights.ToolPrisma:
		return "Prisma"
	case insights.ToolDrizzle:
		return "Drizzle"
	case insights.ToolSupabase:
		return "Supabase"
	case insights.ToolFlyway:
		return "Flyway"
	}
	return string(t)
}

// notMeasured keeps the reasons that apply.
func notMeasured(reasons ...string) []string {
	return slices.DeleteFunc(reasons, func(r string) bool { return r == "" })
}
