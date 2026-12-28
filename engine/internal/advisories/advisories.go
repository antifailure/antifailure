// Package advisories is the security check that finds packages with a known
// vulnerability in the lockfiles of a repository.
//
// WHERE THE ADVISORIES COME FROM. OSV collects the GitHub Advisory Database, the
// Python Packaging Advisory Database and the Go vulnerability database, and
// publishes them as files anybody may download, without a key or a limit. npm's
// own audit service is not used, because its terms forbid passing its security
// data on in another product.
//
// WHAT LEAVES THE MACHINE. No package name and no version. The database comes to
// the machine and the comparison is made here, so all OSV sees is which of three
// ecosystems was asked for. Asking OSV about each package would be a smaller
// transfer, and it would send the names of private packages: a lockfile does not
// say which of its packages are private, and neither a scope nor a registry
// address answers it.
//
// WHAT A CHANGE IS BLAMED FOR. Advisories are published every day about packages
// that have not moved, so a check that failed on every vulnerable package would
// turn every open change red at once for something none of them did. A change
// fails for a vulnerability that its lockfile has and the same lockfile at the
// commit it started from did not. Everything else is one warning.
//
// NOT HAVING LOOKED is a finding of its own. It is a warning that keeps the
// report from saying ready to merge, so it is neither a pass nor the fault of the
// change. Every package of a lockfile is looked up, or counted there, or the file
// is refused. A package that is dropped without a word would read as clean, and
// that is how somebody would bring one in.
package advisories

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os/exec"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/projectgit"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/security"
	"github.com/antifailure/antifailure/engine/pkg/airgap"
)

// Name is the namespace of the keys. It is the one the supply package uses too:
// both are about what a dependency brings in, and the exit code, the check in the
// plan and the read_security_findings tool already know it. The two are never in
// one registry, because this family runs by itself before the environment starts.
const Name = "supply_chain"

const docs = "concepts/vulnerable-packages"

const (
	// KeyBrought is a vulnerable package the change brings in.
	KeyBrought report.PolicyKey = "security.supply_chain.known_vuln"
	// KeyBefore is one that was there before the change.
	KeyBefore report.PolicyKey = "security.supply_chain.known_vuln_before"
	// KeyAccepted is an advisory the change itself says to accept, which somebody
	// has to look at once.
	KeyAccepted report.PolicyKey = "security.supply_chain.known_vuln_accepted"
	// KeyNotCovered is a package no advisory can be matched with, such as one from
	// git, that the change adds or alters. One that was there before is a note.
	KeyNotCovered report.PolicyKey = "security.supply_chain.known_vuln_not_covered"
	// KeyNotChecked is anything that could not be looked at.
	KeyNotChecked report.PolicyKey = "security.supply_chain.known_vuln_not_checked"
)

var titles = map[report.PolicyKey]string{
	KeyBrought:    "This change brings in a package with a known vulnerability.",
	KeyBefore:     "Packages with known vulnerabilities were here before this change.",
	KeyAccepted:   "This change accepts a known vulnerability.",
	KeyNotCovered: "Nobody can say whether some packages have a known vulnerability.",
	KeyNotChecked: "Some packages were not checked for known vulnerabilities.",
}

// maxNamed bounds how many things one finding names.
const maxNamed = 10

// maxShown bounds how many vulnerabilities of one package are described, the
// worst first. One upgrade answers all of them.
const maxShown = 3

// Options is what the family needs from the run it is part of.
type Options struct {
	// Base finds the commit the change is measured against.
	Base func(context.Context) (string, error)
	// Note takes a sentence for the report about something that is not a finding.
	Note func(string)
}

type family struct {
	dir    string
	opts   Options
	url    string
	client *http.Client
	// patience is how long the database is waited for.
	patience time.Duration
}

// New returns the family for the repository dir is in.
func New(dir string, opts Options) security.Family {
	return family{dir: dir, opts: opts, url: databaseURL, patience: patience,
		client: airgap.SameOriginClient(airgap.SiteAdvisories, patience, 0)}
}

// Name identifies the family.
func (family) Name() string { return Name }

// Surfaces is the dependency surface.
func (family) Surfaces() []change.Surface { return []change.Surface{change.SurfaceDependency} }

// Checks is the check the family contributes to the plan and the report.
func (family) Checks() []change.Check { return []change.Check{change.CheckSupplyChain} }

// Licensed is empty: every edition gets this.
func (family) Licensed() string { return "" }

// Keys declares the family's policy keys.
func (family) Keys() []security.KeySpec {
	spec := func(key report.PolicyKey, level report.Level) security.KeySpec {
		return security.KeySpec{Key: key, Default: level, Title: titles[key],
			Docs: docs, Exit: security.ExitFor(key)}
	}
	return []security.KeySpec{
		spec(KeyBrought, report.LevelFail),
		spec(KeyBefore, report.LevelWarn),
		spec(KeyAccepted, report.LevelWarn),
		spec(KeyNotCovered, report.LevelWarn),
		spec(KeyNotChecked, report.LevelWarn),
	}
}

// vulnerability is one advisory about one package in one lockfile.
type vulnerability struct {
	root string
	key
	path     string
	versions []string
	// ids is every name of the advisory, the one to show first.
	ids        []string
	severity   string
	summary    string
	fixed      string
	complexFix bool
}

// An address can also appear in free text such as an acceptance reason.
var addressInText = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.\-]*://[^[:space:]]+`)

func hostsOnly(s string) string { return addressInText.ReplaceAllStringFunc(s, includeName) }

// Probe reads the lockfiles and compares them with the database.
func (f family) Probe(ctx context.Context, in security.Input) ([]report.Finding, error) {
	var out []report.Finding
	emit := func(key report.PolicyKey, finding report.Finding) {
		if level := in.Policy.Level(key); level != report.LevelIgnore {
			finding.Rule, finding.Level, finding.FromPage = string(key), level, true
			finding.NotChecked = key == KeyNotChecked || key == KeyNotCovered
			finding.Where = hostsOnly(display(finding.Where))
			finding.Detail = hostsOnly(finding.Detail)
			finding.Fix = hostsOnly(finding.Fix)
			if finding.Title == "" {
				finding.Title = titles[key]
			}
			out = append(out, finding)
		}
	}

	raw, err := git(ctx, f.dir, "rev-parse", "--show-toplevel")
	top := strings.TrimRight(string(raw), "\r\n")
	var t tree
	if err == nil {
		t, err = checkout(ctx, top)
	}
	if err != nil {
		emit(KeyNotChecked, notChecked([]string{err.Error()}, 0))
		return out, nil
	}
	head := collect(t)
	asking, done := context.WithTimeout(ctx, f.patience)
	db, unread := f.databases(asking, head.files)
	done()
	unread = append(unread, head.dangling...)
	for _, path := range slices.Sorted(maps.Keys(head.failed)) {
		unread = append(unread, display(path)+", because "+head.failed[path])
	}

	var now []*vulnerability
	for _, file := range head.files {
		now = append(now, db.match(file)...)
		if n := unreadable(file.packages); n > 0 {
			unread = append(unread, fmt.Sprintf("%s in %s, whose versions could not be read", count(n, "package"), display(file.path)))
		}
		if n := len(file.unclear); n > 0 {
			unread = append(unread, fmt.Sprintf("%s was not read in full, because %s in it say two things, or something their format does not have (%s)",
				display(file.path), count(n, "package"), oneLine(some(file.unclear))))
		}
		if n := len(file.mismatched); n > 0 {
			unread = append(unread, fmt.Sprintf("%s in %s, whose address is of another package or version than the entry says (%s)",
				count(n, "package"), display(file.path), oneLine(some(file.mismatched))))
		}
	}

	// What the change started from matters only once something was found.
	var base string
	var compared comparison
	if len(now)+len(head.uncovered)+len(db.unsure) > 0 || head.exists[acceptedFile] {
		if base, compared.err = f.base(ctx, top); compared.err == nil {
			compared = compareWith(ctx, top, base, head, db)
		}
	}
	accepted, added, problems := f.accepted(ctx, top, base, head.exists[acceptedFile])
	unread = append(unread, problems...)
	unsure, unsureBefore := compared.unsure(head.files, db)
	if n := len(unsure); n > 0 {
		unread = append(unread, fmt.Sprintf("%s whose versions could not be read (%s)", count(n, "advisory"), oneLine(some(unsure))))
	}

	var brought, before, unclear []*vulnerability
	var newly []acceptance
	var reasons []string
	// Review an exception when it is granted, even before installation.
	for _, a := range accepted {
		if added(a) && !a.over(in.Clock.Now()) && !slices.Contains(newly, a) {
			newly = append(newly, a)
		}
	}
	used := map[acceptance]bool{}
	excused := 0
	for _, v := range now {
		if i := slices.IndexFunc(accepted, func(a acceptance) bool { return a.about(v) && !a.over(in.Clock.Now()) }); i >= 0 {
			used[accepted[i]] = true
			excused++
			continue
		}
		switch answer, why := compared.judge(v); answer {
		case broughtIn:
			brought = append(brought, v)
		case wasBefore:
			before = append(before, v)
		case unknownSince:
			unclear = append(unclear, v)
			if !slices.Contains(reasons, why) {
				reasons = append(reasons, why)
			}
		}
	}

	for _, group := range byPackage(brought) {
		emit(KeyBrought, broughtFinding(group))
	}
	if len(newly) > 0 {
		finding := acceptedFinding(newly, used)
		if compared.err != nil {
			finding.Title = "Known vulnerabilities are accepted here, and it is not known since when."
		}
		emit(KeyAccepted, finding)
	}
	if len(before) > 0 {
		emit(KeyBefore, listed(before, ""))
	}
	if len(unclear) > 0 {
		finding := listed(unclear, "They could not be compared with the base, so nobody can say whether this change brought them in: "+some(reasons)+". ")
		finding.Title = "Packages with known vulnerabilities are here, and it is not known since when."
		finding.Fix = "Make the lockfile readable on the base branch. When the whole commit is missing, fetch the history, with fetch-depth: 0 in GitHub Actions. Then run the check again."
		emit(KeyNotChecked, finding)
	}
	if len(unread) > 0 {
		emit(KeyNotChecked, notChecked(unread, head.omitted))
	}
	var touched []string
	untouched := 0
	for _, u := range head.uncovered {
		n := compared.added(u)
		if n > 0 {
			touched = append(touched, u.says(n))
		}
		switch {
		case !u.whole:
			untouched += len(u.ids) - n
		case n == 0:
			untouched++
		}
	}
	if len(touched) > 0 {
		emit(KeyNotCovered, report.Finding{
			Detail: "This change adds or alters what no advisory can be matched with: " + some(touched) + ".",
			Fix:    "Take the package from its registry, at an exact version. When that is not possible, look at it by hand and set " + string(KeyNotCovered) + " to ignore.",
			Count:  len(touched), Where: "the lockfiles",
		})
	}
	if limits := head.limits(excused, untouched, unsureBefore); len(limits) > 0 {
		// The report knows this opening as one a finished check writes. Nothing
		// that the change touched and nobody could look at may be in it.
		f.opts.Note("Known vulnerabilities: " + strings.Join(limits, "; ") + ".")
	}
	return out, nil
}

// limits is what a run in good order still has to say. What the change did not
// touch is here and holds nothing up: a project with one package from git would
// never be ready to merge again.
func (l lockfiles) limits(excused, untouched int, unsure []string) []string {
	var out []string
	if n := len(unsure); n > 0 {
		out = append(out, fmt.Sprintf("%s whose versions could not be read, about packages this change did not touch (%s)", count(n, "advisory"), oneLine(some(unsure))))
	}
	if untouched > 0 {
		out = append(out, count(untouched, "entry")+" that no advisory can be matched with, such as a package from git, here before this change")
	}
	if len(l.unknown) > 0 {
		unknown := make([]string, len(l.unknown))
		for i, p := range l.unknown {
			unknown[i] = display(p)
		}
		out = append(out, "not looked for in "+some(unknown)+", because this check cannot read that kind of lockfile")
	}
	if excused > 0 {
		out = append(out, fmt.Sprintf("%d accepted in %s", excused, acceptedFile))
	}
	if len(l.skipped) > 0 {
		skipped := make([]string, len(l.skipped))
		for i, p := range l.skipped {
			skipped[i] = display(p)
		}
		out = append(out, "not looked for in "+some(skipped)+", because the folder holds test input or somebody else's code")
	}
	return out
}

// databases reads the advisories about every package in the files, one
// ecosystem beside the other.
func (f family) databases(ctx context.Context, files []lockfile) (database, []string) {
	defer f.client.CloseIdleConnections()
	names := map[string]map[key]bool{}
	for _, file := range files {
		for _, p := range file.packages {
			if names[p.ecosystem] == nil {
				names[p.ecosystem] = map[key]bool{}
			}
			names[p.ecosystem][p.key()] = true
		}
	}
	all := database{records: map[key][]*record{}, unsure: map[key][]string{}}
	var missing []string
	var mu sync.Mutex
	var wg sync.WaitGroup
	for eco, wantedNames := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			db, err := load(ctx, f.client, f.url, eco, wantedNames)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				missing = append(missing, fmt.Sprintf("the %s, because %s", count(len(wantedNames), eco+" package"), oneLine(err.Error())))
				return
			}
			if n := len(db.broken); n > 0 {
				slices.Sort(db.broken)
				missing = append(missing, fmt.Sprintf("%s in the %s database, which could not be read (%s)", count(n, "advisory"), eco, oneLine(some(db.broken))))
			}
			maps.Copy(all.records, db.records)
			maps.Copy(all.unsure, db.unsure)
		}()
	}
	wg.Wait()
	sort.Strings(missing)
	return all, missing
}

// base is the commit the change started from: where its branch left the base
// branch, so that a fix made there since is not held against the change.
func (f family) base(ctx context.Context, top string) (string, error) {
	ref, err := f.opts.Base(ctx)
	if err != nil {
		return "", err
	}
	out, err := git(ctx, top, "merge-base", ref, "HEAD")
	return strings.TrimSpace(string(out)), err
}

// accepted reads the list of accepted advisories, and tells the ones this change
// adds or alters from the ones that were already there.
func (f family) accepted(ctx context.Context, top, base string, tracked bool) (good []acceptance, added func(acceptance) bool, problems []string) {
	raw, err := readRegular(top, acceptedFile, maxAccepted)
	if err != nil {
		if tracked || !errors.Is(err, errGone) {
			problems = []string{acceptedFile + " was not used, because " + err.Error()}
		}
		return nil, func(acceptance) bool { return false }, problems
	}
	good, wrong := parseAccepted(raw)
	for _, w := range wrong {
		problems = append(problems, "an entry in "+acceptedFile+" was not used: "+w)
	}
	var old []acceptance
	if base != "" {
		if raw, showErr := readBlob(ctx, top, base+":"+acceptedFile, maxAccepted); showErr == nil {
			old, _ = parseAccepted(raw)
		}
	}
	return good, func(a acceptance) bool { return !slices.Contains(old, a) }, problems
}

// same reports whether two vulnerabilities are one advisory about one package.
func (v *vulnerability) same(other *vulnerability) bool {
	return v.key == other.key && slices.ContainsFunc(v.ids, func(id string) bool { return slices.Contains(other.ids, id) })
}

// match lists what the database says about the packages of one lockfile. Two
// databases often describe one problem, so records that share a name are one.
func (db database) match(file lockfile) []*vulnerability {
	packages := file.packages
	var out []*vulnerability
	seen := map[pkg]bool{}
	for _, p := range packages {
		if seen[p] {
			continue
		}
		seen[p] = true
		for _, r := range db.records[p.key()] {
			hit, fixed := r.covers(p)
			if !hit {
				continue
			}
			v := &vulnerability{key: p.key(), path: file.path, root: file.root, versions: []string{p.version},
				ids: r.names(), severity: r.severity(), summary: r.Summary, fixed: fixed, complexFix: !r.singleRange()}
			// One record can join two that shared nothing until now.
			out = slices.DeleteFunc(out, func(o *vulnerability) bool {
				if !v.same(o) {
					return false
				}
				v.merge(o)
				return true
			})
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].name != out[j].name {
			return out[i].name < out[j].name
		}
		return out[i].ids[0] < out[j].ids[0]
	})
	return out
}

func (v *vulnerability) merge(o *vulnerability) {
	if len(v.versions)+len(o.versions) <= 2*maxNamed {
		v.versions = union(v.versions, o.versions)
	}
	v.ids = union(v.ids, o.ids)
	// The GitHub name is the one most people can look up, and the shown name has
	// to be the same on every run.
	rank := func(id string) int {
		return slices.IndexFunc([]string{"GO-", "GHSA-", "PYSEC-", "CVE-", ""}, func(p string) bool { return strings.HasPrefix(id, p) })
	}
	sort.SliceStable(v.ids, func(i, j int) bool { return rank(v.ids[i]) < rank(v.ids[j]) })
	if v.severity == "" {
		v.severity = o.severity
	}
	if v.summary == "" {
		v.summary = o.summary
	}
	v.complexFix = v.complexFix || o.complexFix
	v.fixed = later(v.ecosystem, v.fixed, o.fixed)
}

// later is the higher of two versions, either of which may be missing.
func later(eco, a, b string) string {
	x, y := parseVersion(eco, a), parseVersion(eco, b)
	if !x.ok || (y.ok && compare(x, y) < 0) {
		return b
	}
	return a
}

func union(a, b []string) []string {
	out := append(slices.Clone(a), b...)
	sort.Strings(out)
	return slices.Compact(out)
}

func unreadable(packages []pkg) int {
	n := 0
	for _, p := range packages {
		if !parseVersion(p.ecosystem, p.version).ok {
			n++
		}
	}
	return n
}

// byPackage groups the vulnerabilities of one package in one lockfile, which
// one upgrade fixes.
func byPackage(all []*vulnerability) [][]*vulnerability {
	var out [][]*vulnerability
	for _, v := range all {
		if n := len(out); n > 0 && out[n-1][0].root == v.root && out[n-1][0].path == v.path && out[n-1][0].key == v.key {
			out[n-1] = append(out[n-1], v)
			continue
		}
		out = append(out, []*vulnerability{v})
	}
	return out
}

func broughtFinding(group []*vulnerability) report.Finding {
	first := group[0]
	group = slices.Clone(group)
	worst := func(v *vulnerability) int {
		return slices.Index([]string{"", "low", "medium", "moderate", "high", "critical"}, v.severity)
	}
	sort.SliceStable(group, func(i, j int) bool { return worst(group[i]) > worst(group[j]) })
	versions, fixed, unfixed := []string{}, "", false
	lines := make([]string, 0, len(group))
	for _, v := range group {
		versions = union(versions, v.versions)
		fixed = later(v.ecosystem, fixed, v.fixed)
		unfixed = unfixed || v.fixed == ""
		line := v.ids[0]
		if v.severity != "" {
			line += " (" + v.severity + ")"
		}
		if v.summary != "" {
			line += " " + oneLine(v.summary)
		}
		lines = append(lines, line)
	}
	fix := "Take " + first.name + " " + fixed + " or later."
	if !unfixed && slices.ContainsFunc(group, func(v *vulnerability) bool { return v.complexFix }) {
		fix = "Check the affected ranges in each advisory before choosing a release of " + first.name + ". A later release can be vulnerable again."
	} else if unfixed {
		fix = "Not every one of these has a fixed version. Leave " + first.name + " out, or use another package."
	}
	return report.Finding{
		Detail: fmt.Sprintf("%s %s: %s.", first.name, strings.Join(versions, ", "), strings.TrimSuffix(firstOf(lines, maxShown), ".")),
		Fix: fix + " If it cannot hurt what you ship, accept it in " + acceptedFile +
			" with a reason and an end date.",
		Count: len(group), Where: first.path,
	}
}

func listed(all []*vulnerability, intro string) report.Finding {
	lines := make([]string, 0, len(all))
	for _, group := range byPackage(all) {
		ids := make([]string, 0, len(group))
		for _, v := range group {
			ids = append(ids, v.ids[0])
		}
		lines = append(lines, fmt.Sprintf("%s in %s (%s)", group[0].name, display(group[0].path), some(ids)))
	}
	return report.Finding{
		Detail: intro + "They are in " + some(lines) + ".",
		Fix:    "Upgrade them in a change of their own, or accept them in " + acceptedFile + " with a reason and an end date.",
		Count:  len(all), Where: all[0].path,
	}
}

func acceptedFinding(all []acceptance, used map[acceptance]bool) report.Finding {
	var active []string
	lines := make([]string, 0, len(all))
	for _, a := range all {
		line := fmt.Sprintf("%s in %s until %s, because %s", a.ID, a.Package, a.Expires, strings.TrimSuffix(oneLine(a.Reason), "."))
		if used[a] {
			active = append(active, line)
		} else {
			lines = append(lines, line)
		}
	}
	return report.Finding{
		Detail: "It accepts " + firstOf(append(active, lines...), max(maxNamed, len(active))) + ".",
		Fix:    "Read the reason. Nothing else asks about this until the date passes.",
		Count:  len(all), Where: acceptedFile,
	}
}

func notChecked(what []string, omitted int) report.Finding {
	total := len(what) + omitted
	detail := strings.Join(what[:min(len(what), maxNamed)], ", ")
	if total > maxNamed {
		detail += fmt.Sprintf(", and %d more", total-maxNamed)
	}
	return report.Finding{
		Detail: "A known vulnerability in one of these would not be found: " + detail + ".",
		Fix:    "Run the check again where the vulnerability database can be reached and every lockfile can be read.",
		Count:  total, Where: "the lockfiles",
	}
}

// some names the first few of a list and counts the rest.
func some(all []string) string { return firstOf(all, maxNamed) }

func firstOf(all []string, n int) string {
	if extra := len(all) - n; extra > 0 {
		all = append(slices.Clone(all[:n]), fmt.Sprintf("and %d more", extra))
	}
	return strings.Join(all, ", ")
}

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	if stem, found := strings.CutSuffix(what, "y"); found {
		return fmt.Sprintf("%d %sies", n, stem)
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// display is a path as a report shows it. Somebody chose the name of a folder, so
// it can hold a line break, and the line it is in would end there.
func display(p string) string {
	if quoted := strconv.Quote(p); quoted != `"`+p+`"` {
		p = quoted
	}
	return oneLine(p)
}

// oneLine shortens text somebody else wrote to one line.
func oneLine(s string) string {
	const limit = 300
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > limit {
		return string(r[:limit]) + "..."
	}
	return s
}

func git(ctx context.Context, dir string, args ...string) ([]byte, error) {
	out, err := projectgit.Output(ctx, dir, args...)
	if err == nil {
		return out, nil
	}
	said, _, _ := strings.Cut(err.Error(), "\n")
	var exit *exec.ExitError
	if errors.As(err, &exit) && len(exit.Stderr) > 0 {
		said, _, _ = strings.Cut(strings.TrimSpace(string(exit.Stderr)), "\n")
	}
	return nil, fmt.Errorf("git %s failed: %s", args[0], said)
}
