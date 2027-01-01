package env

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/antifailure/antifailure/engine/internal/coverage"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/samepage"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The two copies hold the same data only until something writes. So the pages of each
// are read first of all that is done to it: here in the copy with the change, and as
// the first step of driveBaseline in the other one.

// PageReading is what to read. With no list the pages are looked for.
type PageReading struct {
	RunnerPath string
	Visits     []samepage.Visit
	// Commit is what this copy was made from, when that is not what is checked out.
	Commit string
}

const (
	// mostPages only keeps the report of the runner small. The time is the limit.
	mostPages     = 300
	pageReadingMs = 90_000
	// pagesAgainMs is for a list that was read before. It is longer, so that a slower copy
	// comes to its end as well.
	pagesAgainMs = 150_000
	// pageReadingAll is a limit for all of it, with what a stuck browser takes.
	pageReadingAll = 4 * time.Minute
)

type pagesDoc struct {
	Visits []pageVisitDoc `json:"visits,omitempty"`
	Starts []string       `json:"starts,omitempty"`
	Most   int            `json:"most"`
	MaxMs  int            `json:"max_ms"`
	Commit string         `json:"commit,omitempty"`
}

type pageVisitDoc struct {
	Person  string `json:"person"`
	Address string `json:"address"`
	Enough  int    `json:"enough,omitempty"`
	WaitMs  int    `json:"wait_ms,omitempty"`
}

func visitDocs(visits []samepage.Visit) (out []pageVisitDoc) {
	for _, v := range visits {
		out = append(out, pageVisitDoc{v.Person, v.Address, v.Enough, v.WaitMs})
	}
	return out
}

// ReadPages says what the pages of this copy say, or nothing when the application has
// no pages.
func (o *Orchestrator) ReadPages(ctx context.Context, opts PageReading) (*samepage.Side, error) {
	pages, routes := o.inspects(TestOptions{})
	if !pages {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, pageReadingAll)
	defer cancel()
	status, err := o.Status(ctx)
	if err != nil {
		return nil, err
	}
	if status.URL == "" {
		return nil, errors.New("the copy has no address")
	}
	provisioned, err := o.ProvisionPersonas(ctx)
	if err != nil {
		return nil, err
	}
	doc := pagesDoc{Most: mostPages, MaxMs: pageReadingMs, Commit: cmp.Or(opts.Commit, gitOutput(o.opts.Root, "rev-parse", "HEAD"))}
	doc.Visits = visitDocs(opts.Visits)
	if len(doc.Visits) > 0 {
		doc.Most, doc.MaxMs = len(doc.Visits), pagesAgainMs
	} else {
		doc.Starts = o.pageStarts(ctx, routes)
	}
	job := jobDocument{
		BaseURL: status.URL, Artifacts: filepath.Join(o.opts.Root, StateDir, "artifacts", o.envID),
		Pages: &doc, Personas: o.personaDocs(provisioned), WorkDir: o.opts.Root, Headless: true,
	}
	if self, err := os.Executable(); err == nil {
		job.AF = self
	}
	var rows map[string]int64
	// Without the counts nothing is proven, and an empty list is a question.
	_ = o.inDatabase(ctx, func(ctx context.Context, conn *pgx.Conn) (err error) { rows, err = tableRows(ctx, conn); return err })
	out, err := o.invokeRunner(ctx, opts.RunnerPath, job)
	if err != nil {
		return nil, err
	}
	var result struct {
		Pages *samepage.Side `json:"pages"`
	}
	if err := json.Unmarshal(out, &result); err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFAGT003, "detail", "the runner's output could not be read: "+err.Error())
	}
	if result.Pages == nil {
		return nil, errors.New("the runner read no pages, so it is older than this engine. Run af runner install")
	}
	result.Pages.Rows = rows
	result.Pages.VisitorOnly = provisioned.VisitorOnly()
	return result.Pages, nil
}

// CountOpenings uses the comparison only for a task that asks to open a page.
func (t *TestReport) CountOpenings(m *schema.Manifest, pages *samepage.Result, base []WorkflowResult) {
	// What the inspection found is told by itself, so it need not be clean. It has to have
	// looked, and to the end.
	if pages == nil || t.UI == nil || t.UI.Service != "" || t.UI.Verdict != "pass" && t.UI.Verdict != "fail" ||
		len(uiinspect.Unfinished(t.UI)) > 0 {
		return
	}
	needsUser := func(name string) bool {
		return slices.ContainsFunc(m.Personas, func(p schema.Persona) bool { return p.Name == name && signsIn(p) })
	}
	if needsUser(t.UI.Persona) {
		return
	}
	for _, w := range m.Workflows {
		if !w.OpensStartPage() {
			continue
		}
		if needsUser(w.Persona) && (m.AskedForPersona(w) || !slices.Contains(t.Notes, report.VisitorLimit)) {
			continue
		}
		landed := pages.Opened[cmp.Or(w.StartPath, "/")]
		if landed == "" || !slices.Contains(t.UI.Looked, landed) {
			continue
		}
		opened := func(r WorkflowResult) bool {
			return r.Workflow == w.Name && !r.cannotCompare && r.Outcome.Verdict == "unverified" &&
				r.Outcome.Cause == "page-unreadable" && slices.Contains(r.Visited, landed)
		}
		if !slices.ContainsFunc(base, opened) {
			continue
		}
		for i := range t.Results {
			r := &t.Results[i]
			if opened(*r) {
				r.Outcome.Verdict, r.Outcome.Cause = "pass", "opens-as-before"
				r.Outcome.Detail = "The start page opens as before."
				if n := pages.OtherLines[cmp.Or(w.StartPath, "/")]; n > 0 {
					r.Outcome.Detail = fmt.Sprintf("The start page opens. %d of its lines changed, and nobody judged the new words.", n)
				}
				r.Outcome.Reproduction = nil
				t.Unverified--
				t.Passed++
			}
		}
	}
}

// pageStarts is where to begin: where the workflows begin, then the pages the change
// touches, then every other page of the code that needs no value in its address.
func (o *Orchestrator) pageStarts(ctx context.Context, routes []coverage.Route) []string {
	starts := webStarts(o.workflowDocs(nil))
	changed, _ := uiinspect.ChangedRoutes(o.opts.Root, o.extentOfChange(ctx).files, routes)
	add := func(address string) {
		if strings.HasPrefix(address, "/") && !strings.ContainsAny(address, "[{<*:(") && !slices.Contains(starts, address) {
			starts = append(starts, address)
		}
	}
	for _, a := range changed {
		add(a)
	}
	add("/")
	for _, r := range routes {
		if r.Kind == coverage.KindPage {
			add(r.Pattern)
		}
	}
	return starts
}

// inDatabase looks into the database of this copy.
func (o *Orchestrator) inDatabase(ctx context.Context, look func(context.Context, *pgx.Conn) error) error {
	if !o.opts.Manifest.HasPostgres() {
		return errors.New("the project has no database here")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	s, err := o.openReading(ctx)
	if err != nil {
		return err
	}
	defer s.close()
	conn, err := connectSession(ctx, o, s)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	return look(ctx, conn)
}

type table struct{ Schema, Name string }

func (t table) sql() string { return pgx.Identifier{t.Schema, t.Name}.Sanitize() }

func ownTables(ctx context.Context, conn *pgx.Conn) ([]table, error) {
	rows, err := conn.Query(ctx, `SELECT n.nspname, c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind IN ('r', 'p') AND NOT c.relispartition AND c.relpersistence <> 't'
		AND n.nspname <> 'information_schema' AND n.nspname NOT LIKE 'pg\_%'`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[table])
}

// tableRows counts the rows of each table, and stops at samepage.MostRows in one.
func tableRows(ctx context.Context, conn *pgx.Conn) (map[string]int64, error) {
	tables, err := ownTables(ctx, conn)
	if err != nil {
		return nil, err
	}
	out := map[string]int64{}
	for _, t := range tables {
		var n int64
		if err := conn.QueryRow(ctx, fmt.Sprintf("SELECT count(*) FROM (SELECT 1 FROM %s LIMIT %d) t", t.sql(), samepage.MostRows)).Scan(&n); err != nil {
			return nil, fmt.Errorf("the rows of %s: %w", t.sql(), err)
		}
		out[t.Schema+"."+t.Name] = n
	}
	return out, nil
}

// SamePages hands the list of pages from the copy with the change to the one without
// it, which can be up first and then waits.
type SamePages struct {
	ready        chan struct{}
	Change, Base *samepage.Side
	// Err is why the change was not read, and BaseErr why the base was not.
	Err, BaseErr error
	baseCommit   string
	// base is the copy without the change, kept until release for one more look.
	base    pageReader
	release func() []Leftover
}

type samePagesKey struct{}

// NewSamePages begins a comparison. Every base twin that is asked for with the context
// takes part in it.
func NewSamePages(ctx context.Context) (*SamePages, context.Context) {
	p := &SamePages{ready: make(chan struct{})}
	return p, context.WithValue(ctx, samePagesKey{}, p)
}

// baseIs says which commit the base twin of this context was made from. Its folder has no
// history that could tell.
func baseIs(ctx context.Context, commit string) {
	if p, _ := ctx.Value(samePagesKey{}).(*SamePages); p != nil {
		p.baseCommit = commit
	}
}

type pageReader interface {
	ReadPages(context.Context, PageReading) (*samepage.Side, error)
}

// Hand gives over what was read in the copy with the change. It is called once.
func (p *SamePages) Hand(change *samepage.Side, err error) {
	p.Change, p.Err = change, err
	close(p.ready)
}

// ReadPagesOfBase opens in the base what was opened in the change. What goes wrong with it
// stays with the pages, and the other comparisons go on. The one error is that the run is
// over.
//
// Reading signs in, which sends mail. When one side was not read, PagesOnOneSide says so and
// the two are not compared by what they sent.
func ReadPagesOfBase(ctx context.Context, d pageReader, runner string) error {
	p, _ := ctx.Value(samePagesKey{}).(*SamePages)
	if p == nil {
		return nil
	}
	select {
	case <-p.ready:
	case <-ctx.Done():
		return ctx.Err()
	}
	if p.Change == nil || len(p.Change.Visits) == 0 {
		return nil
	}
	p.Base, p.BaseErr = d.ReadPages(ctx, PageReading{RunnerPath: runner, Visits: p.Change.Visits, Commit: p.baseCommit})
	if p.Base == nil && p.BaseErr == nil {
		p.BaseErr = errors.New("nothing was read")
	}
	return ctx.Err()
}

// HoldForPages says whether the base has to stay, because its pages differ and nobody may
// tell that before both copies were opened once more. That is only possible when the calls of
// both were counted. remove is what Release then does, and nil when somebody else removes it.
func HoldForPages(ctx context.Context, base pageReader, remove func() []Leftover) bool {
	p, _ := ctx.Value(samePagesKey{}).(*SamePages)
	if p == nil || p.Change == nil || p.Base == nil {
		return false
	}
	if got := samepage.Compare(p.Change, p.Base); len(got.Again()) == 0 {
		return false
	}
	p.base, p.release = base, remove
	return true
}

// Release removes the base when it was only kept for the pages, and says what is left of it.
func (p *SamePages) Release() []Leftover {
	if p == nil || p.release == nil {
		return nil
	}
	remove := p.release
	p.base, p.release = nil, nil
	return remove()
}

// Again opens the same pages in both copies at the same time. What could not be read is empty.
func (p *SamePages) Again(ctx context.Context, change pageReader, runner string, visits []samepage.Visit) (later, laterBase *samepage.Side) {
	read := func(d pageReader, commit string) *samepage.Side {
		if d != nil {
			if got, err := d.ReadPages(ctx, PageReading{RunnerPath: runner, Visits: visits, Commit: commit}); err == nil && got != nil {
				return got
			}
		}
		return &samepage.Side{}
	}
	done := make(chan *samepage.Side, 1)
	go func() { done <- read(p.base, p.baseCommit) }()
	later = read(change, "")
	return later, <-done
}

// PagesOnOneSide is whether the pages of only one copy were read to the end, so that the two
// did not go through the same. It is asked when the base is done.
func PagesOnOneSide(ctx context.Context) bool {
	p, _ := ctx.Value(samePagesKey{}).(*SamePages)
	return p != nil && (p.Err != nil || p.BaseErr != nil ||
		p.Change != nil && p.Base != nil && p.Change.VisitorOnly != p.Base.VisitorOnly)
}
