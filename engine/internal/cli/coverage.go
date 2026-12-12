package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/explore"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/traffic"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Route coverage is the static inventory of an application's routes, taken from
// the source and the manifest, with what a run reached marked against it. The
// inventory was already built by the coverage package. Nothing fed it from a
// run until this file, and this file is the whole of that feed: which
// observations a run made, how they become visits, where the stored report
// lives, and the command that prints it.
//
// The claim stays small on purpose. "N of M routes exercised" counts routes the
// source declares that a run reached. It says nothing about whether the routes
// were tested well, and a route no detector can see is not in M at all.

// coverageDir is the directory under the project root where af keeps what it
// records between runs. The traffic profile and the report live beside each
// other in it.
const coverageDir = ".antifailure"

// coverageFileName is the stored report, the last one a run produced.
const coverageFileName = "coverage.json"

// cronFireLedgerName is the ledger of platform cron fires, kept beside the
// report so a fire made by af cron run can reach a later report.
const cronFireLedgerName = "cron-fires.json"

// cronFireLedgerKeep bounds the ledger. A fire is one line, so two hundred of
// them is the recent history a report needs and nothing that grows forever.
const cronFireLedgerKeep = 200

// defaultCoverageMax is how many routes per kind the text report lists.
const defaultCoverageMax = 25

// coverageDraftsName is the file af coverage --draft writes its stubs to, beside
// the stored report. It is replaced each time, and antifailure.yaml is never
// touched: a stub is copied in by a person after they have written its expect.
const coverageDraftsName = "coverage-drafts.yaml"

// draftHeader opens the drafts, on the terminal and in the file. It says what
// the stubs are and what a person does with them, before the YAML starts.
const draftHeader = "# DRAFT workflows for routes no run has reached. Review each one, write its expect list, then copy it into the workflows: list of antifailure.yaml."

// storedCoverage is the report as it is written to disk. It keeps the raw
// visits next to the computed report, so af coverage --refresh can recompute
// against the current source tree and manifest without rerunning anything.
type storedCoverage struct {
	GeneratedAt time.Time        `json:"generated_at"`
	Command     string           `json:"command"`
	Visits      []coverage.Visit `json:"visits"`
	Report      coverage.Report  `json:"report"`
}

// cronFire is one time a platform cron route was fired with af cron run.
type cronFire struct {
	Name string    `json:"name"`
	At   time.Time `json:"at"`
}

// projectRoot is the directory containing the manifest, which is where the
// inventory is read from and where the report is stored. Without a manifest the
// working directory is the root, so a repository with no manifest still gets an
// inventory of whatever framework it has.
func projectRoot(e *Env) string {
	path, err := manifest.Find(e.WorkDir)
	if err != nil {
		return e.WorkDir
	}
	return filepath.Dir(path)
}

// recordCronFire appends one fire to the ledger. It is called only after a fire
// returned without error, and a fire counts whatever status the route answered
// with, because the route was reached. A ledger that cannot be written never
// fails the fire that was already made, so a write error is dropped here.
func recordCronFire(e *Env, name string) {
	path := filepath.Join(e.WorkDir, coverageDir, cronFireLedgerName)
	fires := readCronFireLedger(path)
	fires = append(fires, cronFire{Name: name, At: e.Clock.Now().UTC()})
	if len(fires) > cronFireLedgerKeep {
		fires = fires[len(fires)-cronFireLedgerKeep:]
	}
	data, err := json.MarshalIndent(fires, "", "  ")
	if err != nil {
		return
	}
	_ = writeFileAtomic(e.WorkDir, path, append(data, '\n'), 0o600)
}

// readCronFires returns the fires at or after since. A missing or corrupt ledger
// reads as no fires, because a report that cannot read its ledger should say so
// through the routes it did not reach, not fail the run that asked.
func readCronFires(e *Env, since time.Time) []cronFire {
	all := readCronFireLedger(filepath.Join(e.WorkDir, coverageDir, cronFireLedgerName))
	var out []cronFire
	for _, f := range all {
		if !f.At.Before(since) {
			out = append(out, f)
		}
	}
	return out
}

// readCronFireLedger decodes the ledger at path, or returns nil when it is
// missing or does not parse.
func readCronFireLedger(path string) []cronFire {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var fires []cronFire
	if err := json.Unmarshal(data, &fires); err != nil {
		return nil
	}
	return fires
}

// coverageVisits turns what the engine already records into visits. A workflow's
// start path is declared and not observed, so it marks a route as targeted and
// never as exercised. Everything else here is an observation: a page a browser
// reached, a request it sent, a load request that was actually sent, or a cron
// fire. A cron fire whose name the manifest no longer declares is dropped.
func coverageVisits(m *schema.Manifest, run *report.Run, fires []cronFire) []coverage.Visit {
	var out []coverage.Visit
	if m != nil {
		for _, w := range m.Workflows {
			if w.StartPath == "" {
				continue
			}
			out = append(out, coverage.Visit{
				Source: "workflow:" + w.Name, Method: "GET", Path: w.StartPath, Observed: false,
			})
		}
	}
	if run != nil {
		for _, w := range run.Workflows {
			out = append(out, observedVisits("workflow:"+w.Name, w.Visited, w.Requests)...)
		}
		// An exploration that was unavailable reached nothing it can vouch
		// for, so its partial lists are not read as observations.
		if run.Exploration != nil && run.Exploration.Unavailable == "" {
			for _, x := range run.Exploration.Results {
				out = append(out, observedVisits("exploration:"+x.Name, x.Visited, x.Requests)...)
			}
		}
		// A load route counts only when a request was sent to it. A route the
		// generator named and never sent is not a route the run reached.
		if run.Load != nil && run.Load.Unavailable == "" {
			for _, r := range run.Load.Routes {
				if r.Sent <= 0 {
					continue
				}
				method, path, ok := strings.Cut(strings.TrimSpace(r.Route), " ")
				if !ok {
					continue
				}
				if path = coverage.ReducePath(path); path == "" {
					continue
				}
				out = append(out, coverage.Visit{Source: "load", Method: method, Path: path, Observed: true})
			}
		}
	}
	if m != nil {
		for _, f := range fires {
			svc, ok := cronService(m, f.Name)
			if !ok {
				continue
			}
			out = append(out, coverage.Visit{
				Source: "cron:" + f.Name, Method: svc.CronMethod(), Path: svc.HealthPath, Observed: true,
			})
		}
	}
	return out
}

// observedVisits is the visits one source made: each page it navigated to as a
// GET, and each request it sent with its own method. Every address is reduced
// before it becomes a visit, so only the path and the query parameter names are
// stored, never a host, a fragment, a query value or a minted segment. An address
// that cannot be read is dropped.
func observedVisits(source string, pages []string, requests []explore.Request) []coverage.Visit {
	out := make([]coverage.Visit, 0, len(pages)+len(requests))
	for _, p := range pages {
		if path := coverage.ReducePath(p); path != "" {
			out = append(out, coverage.Visit{Source: source, Method: "GET", Path: path, Observed: true})
		}
	}
	for _, r := range requests {
		if path := coverage.ReducePath(r.Path); path != "" {
			out = append(out, coverage.Visit{Source: source, Method: r.Method, Path: path, Observed: true})
		}
	}
	return out
}

// cronService finds the manifest service a fire names, and reports whether it is
// a platform cron that calls a route. A process cron has no route to reach.
func cronService(m *schema.Manifest, name string) (schema.Service, bool) {
	for _, s := range m.Services {
		if s.Name == name && s.IsHTTPCron() {
			return s, true
		}
	}
	return schema.Service{}, false
}

// coverageProfile reads the production traffic profile that orders untouched
// routes by how much production uses them. The profile is used only when it is
// fresh. A refused profile is returned as a reason and no routes, because a stale
// mix must never quietly order the work. A project with no declared profile gets
// the one at .antifailure/traffic.json if it exists, and nothing otherwise.
func coverageProfile(e *Env, m *schema.Manifest, root string) ([]coverage.ProfileRoute, string) {
	path := filepath.Join(root, coverageDir, "traffic.json")
	maxAge := traffic.DefaultMaxAge
	if m != nil && m.Load != nil && m.Load.Traffic != nil && m.Load.Traffic.Profile != "" {
		path = m.Load.Traffic.Profile
		if !filepath.IsAbs(path) {
			path = filepath.Join(root, path)
		}
		if d, err := manifest.ParseDuration(m.Load.Traffic.MaxAge); err == nil && d > 0 {
			maxAge = d
		}
	} else if _, err := os.Stat(path); err != nil {
		return nil, ""
	}
	p, why := traffic.Load(path, maxAge, e.Clock.Now())
	if why != "" {
		return nil, why
	}
	routes := make([]coverage.ProfileRoute, 0, len(p.Routes))
	for _, r := range p.Routes {
		routes = append(routes, coverage.ProfileRoute{Method: r.Method, Path: r.Path, Requests: r.Requests})
	}
	return routes, ""
}

// computeCoverage builds the report for the visits it is given, stores it with
// those visits, and returns it. Saving can fail, and that is a note on the report
// rather than an error, because the run that asked for coverage has already
// finished and must not fail for a file it could not write.
func computeCoverage(e *Env, m *schema.Manifest, root string, visits []coverage.Visit, command string, extra []string) *coverage.Report {
	inv := coverage.Enumerate(root, m, coverage.DefaultDetectors()...)
	profile, note := coverageProfile(e, m, root)
	rep := coverage.Compute(inv, visits, coverage.Options{
		Profile:     profile,
		ProfileNote: note,
		MinRatio:    report.Configure(m.Policy).CoverageMinRatio,
	})
	rep.Notes = append(rep.Notes, extra...)

	stored := storedCoverage{GeneratedAt: e.Clock.Now().UTC(), Command: command, Visits: visits, Report: rep}
	if err := saveCoverage(root, stored); err != nil {
		rep.Notes = append(rep.Notes, "the coverage report could not be saved, so af coverage will not show this run: "+oneLine(err))
	}
	return &rep
}

// buildCoverage is the report for one run: the visits the run made and the cron
// fires since the run started, against the inventory of the project.
//
// When the environment never ran, the run has no workflow results and no visit
// was observed. The inventory is still reported, with every route untouched, and
// a note says why, so an unbuilt environment reads as nothing exercised rather
// than as a report with no coverage section.
func buildCoverage(e *Env, m *schema.Manifest, run *report.Run, since time.Time, command string) *coverage.Report {
	root := projectRoot(e)
	visits := coverageVisits(m, run, readCronFires(e, since))

	var extra []string
	if !anyObserved(visits) && (run == nil || (len(run.Workflows) == 0 && run.Declared > 0)) {
		extra = append(extra, "the environment did not run, so no route was exercised")
	}
	return computeCoverage(e, m, root, visits, command, extra)
}

// anyObserved reports whether at least one visit was observed rather than only
// declared.
func anyObserved(visits []coverage.Visit) bool {
	for _, v := range visits {
		if v.Observed {
			return true
		}
	}
	return false
}

// attachCoverage is the one place a finished af ci run gets its coverage. It
// fills the run's coverage section and adds the finding a shortfall raises under
// the manifest's policy, so the verdict and the exit code agree with the report.
func attachCoverage(e *Env, m *schema.Manifest, run *report.Run, since time.Time, gate report.Policy) {
	run.Coverage = buildCoverage(e, m, run, since, "ci")
	run.Findings = append(run.Findings, report.CoverageFindings(run.Coverage, gate)...)
}

// testCoverage is the coverage af test reports. It is built from the workflow
// results alone, because af test runs no load, exploration or cron fire of its
// own, and it never fails the command it is part of.
func testCoverage(e *Env, m *schema.Manifest, results []env.WorkflowResult, since time.Time) *coverage.Report {
	run := report.Run{Workflows: reportWorkflows(results), Declared: len(m.Workflows)}
	return buildCoverage(e, m, &run, since, "test")
}

// saveCoverage writes the stored report for a project root.
func saveCoverage(root string, s storedCoverage) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(root, filepath.Join(root, coverageDir, coverageFileName), append(data, '\n'), 0o600)
}

// loadCoverage reads the stored report for a project root. A report that was
// never written wraps fs.ErrNotExist, so the command can say so plainly.
func loadCoverage(root string) (storedCoverage, error) {
	data, err := os.ReadFile(filepath.Join(root, coverageDir, coverageFileName))
	if err != nil {
		return storedCoverage{}, err
	}
	var s storedCoverage
	if err := json.Unmarshal(data, &s); err != nil {
		return storedCoverage{}, fmt.Errorf("the stored coverage report is damaged: %w", err)
	}
	return s, nil
}

// writeFileAtomic writes through a temporary file in the same directory and a
// rename, so an interrupted write leaves the previous file and never a truncated
// one. The directory is created private to the owner's group.
//
// path must be a file directly inside root's .antifailure directory. The write
// is refused, and nothing is created, when that directory is a symlink or not a
// directory, when the file itself is a symlink, or when the resolved directory
// is not inside the resolved root. A repository can ship .antifailure as a
// symlink, and without these checks af would write its reports outside the
// project.
func writeFileAtomic(root, path string, data []byte, perm os.FileMode) error {
	store := filepath.Join(root, coverageDir)
	dir := filepath.Dir(path)
	if filepath.Clean(dir) != filepath.Clean(store) {
		return fmt.Errorf("refusing to write %s: it is not inside %s", path, store)
	}
	if info, err := os.Lstat(store); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("refusing to write under %s: it is a symlink or not a directory", store)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to write %s: it is a symlink", path)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	if err := ensureResolvedInside(root, dir); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".coverage-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// ensureResolvedInside refuses a dir whose symlinks resolve to a place outside
// root's resolved path. The root itself may sit behind a symlink (a temporary
// directory on macOS does), so both sides are resolved before they are compared.
func ensureResolvedInside(root, dir string) error {
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	resolvedDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(resolvedRoot, resolvedDir)
	if err != nil || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("refusing to write %s: it resolves outside %s", dir, resolvedRoot)
	}
	return nil
}

// oneLine keeps an error on one line of a note.
func oneLine(err error) string {
	return strings.Join(strings.Fields(err.Error()), " ")
}

func newCoverageCommand(e *Env) *cobra.Command {
	var refresh bool
	var perKind int
	var draft bool
	var limit int
	cmd := &cobra.Command{
		Use:   "coverage",
		Short: "Print how many of the application's routes the last run reached",
		Long: strings.TrimSpace(`
Prints the route coverage the last af ci or af test stored. The routes are the
ones found in the source: pages, API handlers and manifest crons. A route counts
as exercised when a workflow's browser reached it, an exploration visited or
requested it, a load run sent it a request, or a platform cron fired it. A
workflow's start path only targets a route and does not count as exercising it.

This counts routes the last run reached out of the routes found in the source.
It does not say the routes were tested well, and a framework with no detector
is not counted at all, so the total is only as complete as the detectors are.

--refresh recomputes the report against the source tree and manifest as they
are now, and includes any cron fires recorded since the report was made. Use it
after editing code, or after af cron run, without running the workflows again.

--draft drafts a workflow stub for each group of page routes no run has
reached, and prints them as YAML under a DRAFT header. The stubs are written to
.antifailure/coverage-drafts.yaml as well, and antifailure.yaml is never
changed. A stub is tagged draft and has no expect: write one before relying on
it, then copy the stub into the workflows list. --limit caps how many stubs are
drafted; the groups past the cap are counted in the output.`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if cmd.Flags().Changed("limit") && !draft {
				return errors.New("--limit only applies with --draft")
			}
			root := projectRoot(e)
			stored, err := loadCoverage(root)
			if errors.Is(err, fs.ErrNotExist) {
				// Said in plain words on the terminal, then a nonzero exit. The
				// error text stays lower case, as every Go error does.
				e.Out.Println("No run has stored a coverage report yet. Run `af ci` or `af test` first.")
				return silent(errors.New("no stored coverage report"))
			}
			if err != nil {
				return err
			}
			if refresh {
				path, err := manifest.Find(e.WorkDir)
				if err != nil {
					return err
				}
				m, err := manifest.Load(path)
				if err != nil {
					return err
				}
				// Observed visits are kept as they were recorded. Declared ones
				// come from the manifest as it is now, so an edited start path is
				// read as it is today.
				var visits []coverage.Visit
				for _, v := range stored.Visits {
					if v.Observed {
						visits = append(visits, v)
					}
				}
				visits = append(visits, coverageVisits(m, nil, readCronFires(e, stored.GeneratedAt))...)
				rep := computeCoverage(e, m, root, visits, "coverage --refresh", nil)
				stored.Report = *rep
			}

			if draft {
				return draftCoverage(e, root, stored.Report, limit)
			}
			if e.Out.Format == FormatJSON {
				return e.Out.JSON(stored.Report)
			}
			e.Out.Printf("Generated %s by af %s\n", stored.GeneratedAt.Format(time.RFC3339), coverage.Sanitize(stored.Command))
			text := stored.Report.Text(perKind)
			if text == "" {
				e.Out.Println("The stored report names no route and no note.")
				return nil
			}
			e.Out.Raw(text)
			return nil
		},
	}
	cmd.Flags().BoolVar(&refresh, "refresh", false,
		"Recompute from the current source and manifest, with cron fires recorded since the report was made")
	cmd.Flags().IntVar(&perKind, "max", defaultCoverageMax,
		"How many routes of each kind the text report lists")
	cmd.Flags().BoolVar(&draft, "draft", false,
		"Draft a workflow stub for each group of page routes no run has reached, printed as YAML and written to .antifailure/coverage-drafts.yaml")
	cmd.Flags().IntVar(&limit, "limit", 0,
		"With --draft, the most stubs to draft; 0 drafts every group")
	return cmd
}

// draftCoverage drafts workflow stubs from a report and prints them. The stubs
// are written to coverage-drafts.yaml beside the stored report, and antifailure.yaml
// is never read for writing or changed. Existing workflows are read from the
// manifest so a stub never repeats or replaces one a person wrote. Without a
// manifest the drafts cannot be checked against existing workflows, and the
// output says so.
func draftCoverage(e *Env, root string, rep coverage.Report, limit int) error {
	var existing []schema.Workflow
	var persona string
	var manifestNote string
	if path, err := manifest.Find(e.WorkDir); err == nil {
		m, err := manifest.Load(path)
		if err != nil {
			return err
		}
		existing = m.Workflows
		persona = draftPersonaName(m.Personas)
	} else {
		manifestNote = "no antifailure.yaml was found, so the drafts could not be checked against the workflows you already have"
	}

	prefixes, protectedNote := coverage.ProtectedPrefixes(root)
	result := coverage.DraftWorkflows(rep.Routes, existing, prefixes, persona, limit)
	if protectedNote != "" {
		result.Notes = append(result.Notes, protectedNote)
	}
	if manifestNote != "" {
		result.Notes = append(result.Notes, manifestNote)
	}

	path := filepath.Join(root, coverageDir, coverageDraftsName)
	content, err := renderDrafts(result, path)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(root, path, content, 0o600); err != nil {
		return fmt.Errorf("the drafts could not be written to %s: %w", path, err)
	}

	if e.Out.Format == FormatJSON {
		return e.Out.JSON(result)
	}
	if len(result.Drafts) == 0 {
		e.Out.Println("No workflow was drafted. The notes say why.")
		for _, n := range result.Notes {
			e.Out.Println("  " + coverage.Sanitize(n))
		}
		return nil
	}
	e.Out.Raw(string(content))
	return nil
}

// renderDrafts is the text af coverage --draft prints and writes: the header,
// the path, each stub as one item of a YAML list, then the notes as comments. A
// list item is what a person pastes under the workflows key, so nothing else
// needs to be removed first.
func renderDrafts(result coverage.DraftResult, path string) ([]byte, error) {
	var b strings.Builder
	b.WriteString(draftHeader + "\n")
	b.WriteString("# Also written to " + coverage.Sanitize(path) + ".\n")
	if len(result.Drafts) > 0 {
		workflows := make([]schema.Workflow, 0, len(result.Drafts))
		for _, d := range result.Drafts {
			workflows = append(workflows, d.Workflow)
		}
		var buf strings.Builder
		enc := yaml.NewEncoder(&buf)
		enc.SetIndent(2)
		if err := enc.Encode(workflows); err != nil {
			return nil, fmt.Errorf("render the drafts: %w", err)
		}
		if err := enc.Close(); err != nil {
			return nil, fmt.Errorf("render the drafts: %w", err)
		}
		b.WriteString("\n")
		b.WriteString(buf.String())
	}
	if len(result.Notes) > 0 {
		b.WriteString("\n# Notes:\n")
		for _, n := range result.Notes {
			b.WriteString("# - " + coverage.Sanitize(n) + "\n")
		}
	}
	return []byte(b.String()), nil
}

// draftPersonaName is the persona a drafted workflow signs in as when its start
// path is protected: the one named member when the manifest declares it,
// otherwise the first persona declared, otherwise none.
func draftPersonaName(personas []schema.Persona) string {
	for _, p := range personas {
		if p.Name == "member" {
			return p.Name
		}
	}
	if len(personas) > 0 {
		return personas[0].Name
	}
	return ""
}

// exploreRequests converts the requests a workflow result carries into the shape
// the report and an exploration share, so one reader serves both. A nil input
// stays nil: an older runner that emitted no requests must read as no
// observation, and an empty slice would read as a workflow that sent nothing.
func exploreRequests(in []env.ObservedRequest) []explore.Request {
	if in == nil {
		return nil
	}
	out := make([]explore.Request, 0, len(in))
	for _, r := range in {
		out = append(out, explore.Request{Method: r.Method, Path: r.Path})
	}
	return out
}
