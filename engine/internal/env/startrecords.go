package env

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/hostshell"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The records of a database before and after a deploy of the change.
//
// The rehearsal starts from the golden, and there are projects whose golden has
// nothing to lose. Without a seed it is empty, and the app fills it after it has
// migrated. With a seed that migrates, the seed ran with the code of the change, so
// the golden is already past the migration. Here the version before the change makes
// its own database, and the change is then started on that one, as a deploy does it.

const recordsSuffix = " (records)"

// CountsRecords is whether this project wants to hear about lost records.
func (o *Orchestrator) CountsRecords() bool {
	cfg := insights.Configure(o.opts.Manifest.Insights)
	return o.opts.Manifest.HasPostgres() && cfg.Enabled && cfg.MigrationRehearsal
}

// CountRecords counts what is in the database of this environment, or returns nil. Schema
// is that the change touches the schema, so an app that is still migrating is waited for.
func (o *Orchestrator) CountRecords(ctx context.Context, schema bool) *insights.Records {
	atLeast := time.Duration(0)
	if withoutPort(o.opts.Manifest) != "" {
		atLeast = quietStart
		if schema {
			atLeast = slowStart
		}
	}
	if !o.CountsRecords() {
		return nil
	}
	s, err := o.openReading(ctx)
	if err != nil {
		return nil
	}
	defer s.close()
	conn, err := connectSession(ctx, o, s)
	if err != nil {
		return nil
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	return insights.ReadRecords(ctx, conn, atLeast)
}

// values compares the filled values of this environment over a connection of its own. done
// ends it.
func (o *Orchestrator) values(ctx context.Context) (values *insights.Values, done func()) {
	s, err := o.openReading(ctx)
	if err != nil {
		return insights.NewValues(nil), func() {}
	}
	defer s.close()
	conn, err := connectSession(ctx, o, s)
	if err != nil {
		return insights.NewValues(nil), func() {}
	}
	return insights.NewValues(conn), func() { _ = conn.Close(context.WithoutCancel(ctx)) }
}

// slowStart is how long an app may take to migrate when it has a service without a
// port. Nothing says when such a service is ready.
const slowStart = 20 * time.Second

// quietStart is the same for a change that touches no schema. Every run waits for it.
const quietStart = 5 * time.Second

// withoutPort names a service that runs all the time and has no port, or nothing.
func withoutPort(m *schema.Manifest) string {
	for _, s := range m.Services {
		if s.Port == 0 && s.Kind != schema.ServiceCron {
			return s.Name
		}
	}
	return ""
}

// whyNot is a reason that is written for the report.
type whyNot string

func (w whyNot) Error() string { return string(w) }

// ShortCause is what the report may say about a copy that did not start: the code and
// the service. The error itself can end in the log of a program, with somebody's data.
func ShortCause(err error) string {
	var why whyNot
	if errors.As(err, &why) {
		return string(why)
	}
	const rest = "the log of this run has the details"
	var coded *aferrors.Error
	if !errors.As(err, &coded) {
		return rest
	}
	if coded.Code() == aferrors.AFRUN040 && coded.Fields["detail"] == hostshell.MissingShell {
		return strings.TrimSuffix(hostshell.MissingShell, ".")
	}
	out := string(coded.Code())
	if name := coded.Fields["service"]; name != "" {
		out += " in " + name
	}
	return out + ", " + rest
}

// StartRecords is what the comparison found, and what its teardown left behind.
type StartRecords struct {
	Rehearsal insights.Rehearsal
	Leftover  []Leftover
}

// CompareStartRecords starts the version at rev three times on a database of its own,
// then the change on that same database, and compares the records.
func (o *Orchestrator) CompareStartRecords(ctx context.Context, rev, golden string, ttl time.Duration) (found StartRecords, rerr error) {
	tree, clean, err := o.baselineTree(ctx, rev)
	if err != nil {
		return found, err
	}
	defer clean()
	was, err := o.baselineOrchestrator(tree, golden, recordsSuffix)
	if err != nil {
		return found, err
	}
	seed := o.opts.Manifest.Database.Seed
	if seed != "" {
		// Its own tree, because what the seed needs from outside git must not get into
		// an image.
		seedTree, cleanSeed, err := o.baselineTree(ctx, rev)
		if err != nil {
			return found, err
		}
		defer cleanSeed()
		if err := o.copyDependencies(ctx, seed, seedTree); err != nil {
			return found, err
		}
		was.opts.SeedRoot, was.opts.PinGolden = seedTree, ""
	}
	was.MarkEphemeral(ttl)

	defer func() {
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
		defer cancel()
		found.Leftover = leftBehind(was.Down(c))
		if was.filled != "" {
			if err := was.destroyGolden(c, was.filled); err != nil {
				found.Leftover = append(found.Leftover, Leftover{Line: "database copy " + was.filled + ": " + err.Error()})
			}
		}
	}()
	up, err := was.Up(ctx)
	if err := o.allStarted(up, err, "the version before this change", ""); err != nil {
		return found, err
	}
	values, done := was.values(ctx)
	defer done()
	base := []*insights.Records{was.CountRecords(ctx, true)}
	values.Keep(ctx, base[0])
	for n := 1; n <= 2; n++ {
		again, err := was.restarted(n)
		if err != nil {
			return found, err
		}
		up, err := again.up(ctx, true, nil)
		if err := o.allStarted(up, err, "the version before this change", " a second time"); err != nil {
			return found, err
		}
		base = append(base, was.CountRecords(ctx, true))
		values.Again(ctx, base[n])
	}

	values.Triggers(ctx)
	opts := was.opts
	opts.envID = was.envID
	opts.BuildRoot, opts.Progress = "", func(line string) { o.progress("records: " + line) }
	is, err := New(opts)
	if err != nil {
		return found, err
	}
	is.MarkEphemeral(ttl)
	up, err = is.up(ctx, true, nil)
	if err := o.allStarted(up, err, "this change", " on the database of the version before it"); err != nil {
		return found, err
	}
	after := is.CountRecords(ctx, true)
	if base[2] == nil || after == nil {
		return found, whyNot("the records in the database could not be counted")
	}
	values.Compare(ctx, after)
	after.Emptied = emptiedAt(up)
	added, err := o.askGit(ctx, "diff", "--relative", "--no-color", "--no-ext-diff", "-U0", rev, "--", ".", ":(exclude)*.md")
	if err != nil {
		return found, whyNot("git could not list the lines of this change")
	}
	var lines []string
	for _, line := range strings.Split(added, "\n") {
		if text, ok := strings.CutPrefix(line, "+"); ok {
			lines = append(lines, text)
		}
	}
	found.Rehearsal = insights.CompareStarts(base, after, values, lines)
	if silent := withoutPort(o.opts.Manifest); silent != "" {
		found.Rehearsal.RecordNotes = append(found.Rehearsal.RecordNotes, fmt.Sprintf("The %s service has no port that says when it is "+
			"ready, so the records were counted %d seconds after the start. What it does to them later was not seen.", silent, int(slowStart.Seconds())))
	}
	return found, nil
}

// emptiedAt is what this start removed itself, before the migrations and after them.
func emptiedAt(up *Result) insights.Emptied {
	if up.Sessions == nil {
		return insights.Emptied{}
	}
	why := map[personas.How]string{
		personas.WithSession:      "Antifailure removes real people's sessions and what belongs to them at every start",
		personas.SessionReference: "Antifailure takes the reference to a session off at every start",
		personas.FurtherReference: "Antifailure takes the reference to a record that goes with a session off at every start",
		personas.ProviderToken:    "Antifailure clears the tokens of real people at every start",
	}
	of := func(all []personas.Taken) map[insights.TakenFrom]insights.Taken {
		out := map[insights.TakenFrom]insights.Taken{}
		for _, t := range all {
			at := insights.TakenFrom{Table: t.Table, Column: t.Column}
			out[at] = insights.Taken{Count: out[at].Count + t.Count, Why: why[t.How]}
		}
		return out
	}
	return insights.Emptied{Old: of(up.Sessions.Branch.Taken), New: of(up.Sessions.Migrated.Taken)}
}

// allStarted is why the records after this start say nothing, or nil. An optional service
// that did not start is no error of af up, but it can be the one that migrates.
func (o *Orchestrator) allStarted(up *Result, err error, who, where string) error {
	if err != nil {
		o.progress("records: " + o.shareLog(err.Error()))
		return whyNot(who + " did not start" + where + " (" + ShortCause(err) + ")")
	}
	for _, s := range up.Services {
		if s.State == provider.NotStarted {
			return whyNot(who + " did not start " + s.Name + where)
		}
	}
	return nil
}

// restarted is the same environment with one more variable, so that every service is
// started again and its migrate command runs again.
func (o *Orchestrator) restarted(n int) (*Orchestrator, error) {
	opts, m := o.opts, *o.opts.Manifest
	m.Services = slices.Clone(m.Services)
	for i := range m.Services {
		m.Services[i].Env = append(slices.Clone(m.Services[i].Env), schema.EnvVar{Name: "AF_START", Value: strconv.Itoa(n + 1)})
	}
	opts.Manifest, opts.envID = &m, o.envID
	next, err := New(opts)
	if err == nil {
		next.MarkEphemeral(o.ephemeralTTL)
	}
	return next, err
}

// copyDependencies copies the installed packages, which git ignores and a seed command
// needs. Copied and not linked, because a seed may write there. Anything else that git
// ignores was made from the change, so a seed that names it cannot be the old one.
func (o *Orchestrator) copyDependencies(ctx context.Context, seed, to string) error {
	out, err := o.askGit(ctx, "ls-files", "--others", "--ignored", "--exclude-standard", "--directory", "-z", "--", ".")
	if err != nil {
		return whyNot("git could not list what the seed command needs")
	}
	words := wordsOf(seed)
	for _, name := range strings.Split(out, "\x00") {
		name = strings.TrimSuffix(name, "/")
		target, ok := confined(to, name)
		if name == "" || !ok {
			continue
		}
		from := filepath.Join(o.opts.Root, name)
		_, notVenv := os.Stat(filepath.Join(from, "pyvenv.cfg"))
		if base := filepath.Base(name); base != "node_modules" && base != "vendor" && notVenv != nil {
			if slices.ContainsFunc(words, func(w string) bool { return strings.HasPrefix(slashed(w)+"/", name+"/") }) {
				return whyNot("the seed command uses " + name + ", which is not in git, so the version before this change has none")
			}
			continue
		}
		// Links stay links. The packages can be many, so a run that was stopped ends here.
		if ctx.Err() != nil || os.CopyFS(target, os.DirFS(from)) != nil {
			return whyNot("the packages for the seed command could not be copied")
		}
	}
	return nil
}

// wordsOf are the words of a command, without what a shell writes around them.
func wordsOf(command string) []string {
	return strings.FieldsFunc(command, func(r rune) bool { return strings.ContainsRune(" \t\n\"'=;&|<>()", r) })
}

func (o *Orchestrator) destroyGolden(ctx context.Context, version string) error {
	s, err := o.open(ctx, "af ci")
	if err != nil {
		return err
	}
	defer s.close()
	return s.dbProv.DestroyGolden(ctx, version)
}
