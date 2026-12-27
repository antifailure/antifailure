package advisories

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/pip"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/security"
	"github.com/antifailure/antifailure/engine/pkg/airgap"
)

// osv stands in for the database: one zip file for each ecosystem.
type osv struct {
	*httptest.Server
	mu    sync.Mutex
	files map[string][]byte
	// before runs ahead of each answer and may give one itself.
	before func(w http.ResponseWriter, r *http.Request) (answered bool)
	seen   []string
	sent   int
}

type counted struct {
	http.ResponseWriter
	n *int
}

func (c counted) Write(p []byte) (int, error) {
	*c.n += len(p)
	return c.ResponseWriter.Write(p)
}

func newOSV(t *testing.T) *osv {
	t.Helper()
	o := &osv{files: map[string][]byte{}}
	o.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		o.mu.Lock()
		defer o.mu.Unlock()
		var body bytes.Buffer
		_, _ = body.ReadFrom(r.Body)
		o.seen = append(o.seen, fmt.Sprint(r.Method, r.URL, r.Header, body.String()))
		if o.before != nil && o.before(w, r) {
			return
		}
		raw, found := o.files[r.URL.Path]
		if !found {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("ETag", fmt.Sprintf("%q", fmt.Sprint(len(raw))))
		http.ServeContent(counted{w, &o.sent}, r, "", time.Time{}, bytes.NewReader(raw))
	}))
	t.Cleanup(o.Close)
	for _, eco := range []string{npm, pypi, golang} {
		o.publish(t, eco, advisory("GHSA-other", eco, "other", "1.0.0"), advisory("GO-other", eco, "other", "1.0.0"))
	}
	return o
}

func (o *osv) publish(t *testing.T, eco string, records ...string) {
	t.Helper()
	o.publishAfter(t, eco, 0, records...)
}

// publishAfter puts a malware record of a size behind the others, so that the
// index at the end of the file is that far from the records at its start.
func (o *osv) publishAfter(t *testing.T, eco string, malware int, records ...string) {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	write := func(name string, body []byte) {
		w, err := z.Create(name)
		require.NoError(t, err)
		_, err = w.Write(body)
		require.NoError(t, err)
	}
	for i, r := range records {
		var id struct{ ID string }
		if json.Unmarshal([]byte(r), &id) != nil {
			id.ID = fmt.Sprintf("GHSA-broken-%d", i)
		}
		write(id.ID+".json", []byte(r))
	}
	if malware > 0 {
		noise := make([]byte, malware)
		_, _ = rand.Read(noise)
		write("MAL-2026-1.json", noise)
	}
	require.NoError(t, z.Close())
	o.files["/"+eco+"/all.zip"] = buf.Bytes()
}

// advisory is a record about every version of a package below fixed.
func advisory(id, eco, name, fixed string, aliases ...string) string {
	events := []map[string]string{{"introduced": "0"}}
	if fixed != "" {
		events = append(events, map[string]string{"fixed": fixed})
	}
	raw, _ := json.Marshal(map[string]any{
		"id": id, "aliases": aliases, "summary": "It is bad", "database_specific": map[string]any{"severity": "HIGH"},
		"affected": []any{map[string]any{
			"package": map[string]string{"ecosystem": eco, "name": name},
			"ranges":  []any{map[string]any{"type": "SEMVER", "events": events}},
		}},
	})
	return string(raw)
}

func npmLock(packages ...string) string {
	entries := []string{`"":{"name":"app"}`}
	for _, p := range packages {
		name, version, _ := cutLast(p, "@")
		entries = append(entries, fmt.Sprintf(`"node_modules/%s":{"version":%q}`, name, version))
	}
	return `{"lockfileVersion":3,"packages":{` + strings.Join(entries, ",") + `}}`
}

type repo struct {
	t   *testing.T
	dir string
}

func newRepo(t *testing.T) repo {
	t.Helper()
	r := repo{t: t, dir: t.TempDir()}
	r.git("init", "-q", "-b", "main")
	r.write("README.md", "hello")
	r.commit()
	return r
}

func (r repo) git(args ...string) {
	r.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", r.dir, "-c", "user.name=t", "-c", "user.email=t@example.com",
		"-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}, args...)...)
	out, err := cmd.CombinedOutput()
	require.NoError(r.t, err, string(out))
}

func (r repo) write(path, body string) {
	r.t.Helper()
	full := filepath.Join(r.dir, filepath.FromSlash(path))
	require.NoError(r.t, os.MkdirAll(filepath.Dir(full), 0o755))
	require.NoError(r.t, os.WriteFile(full, []byte(body), 0o600))
}

func (r repo) commit() {
	r.t.Helper()
	r.git("add", "-A")
	r.git("commit", "-q", "-m", "x")
}

// branch commits what is written and starts the change from there.
func (r repo) branch() {
	r.t.Helper()
	r.commit()
	r.git("checkout", "-q", "-b", "change")
}

type outcome struct {
	t        *testing.T
	findings []report.Finding
	notes    []string
}

var today = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

func probe(r repo, o *osv, alter ...func(*family, *report.Policy)) outcome {
	r.t.Helper()
	out := outcome{t: r.t}
	f := New(r.dir, Options{
		Note: func(s string) { out.notes = append(out.notes, s) },
		Base: func(context.Context) (string, error) { return "main", nil },
	}).(family)
	f.url = o.URL
	policy := report.Policy{Security: map[report.PolicyKey]report.Level{}}
	for _, k := range f.Keys() {
		policy.Security[k.Key] = k.Default
	}
	for _, a := range alter {
		a(&f, &policy)
	}
	var err error
	out.findings, err = f.Probe(context.Background(), security.Input{Policy: policy, Clock: fixedClock{}})
	require.NoError(r.t, err)
	return out
}

type fixedClock struct{ clock.Real }

func (fixedClock) Now() time.Time { return today }

// markdown is the report of a run in which all else went well.
func (o outcome) markdown() string {
	return report.Run{Declared: 1, Workflows: []report.Workflow{{Name: "sign-in", Verdict: report.VerdictPass}},
		Findings: o.findings, Notes: o.notes}.Markdown()
}

// is requires exactly these keys, in order, and returns the findings.
func (o outcome) is(keys ...report.PolicyKey) []report.Finding {
	o.t.Helper()
	got := []report.PolicyKey{}
	for _, f := range o.findings {
		got = append(got, report.PolicyKey(f.Rule))
	}
	if len(keys) == 0 {
		keys = []report.PolicyKey{}
	}
	require.Equal(o.t, keys, got, "%+v", o.findings)
	return o.findings
}

func TestAVulnerablePackageTheChangeAddsFails(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ file, eco, id, pkg, body, version string }{
		"npm":    {"package-lock.json", npm, "GHSA-1", "bad", npmLock("fine@1.0.0", "bad@1.0.0"), "1.0.0"},
		"go":     {"go.mod", golang, "GO-1", "example.com/bad", "module m\ngo 1.26\nrequire example.com/bad v1.0.0\n", "v1.0.0"},
		"python": {"requirements.txt", pypi, "PYSEC-1", "Bad.Name", "bad_name==1.0\n", "1.0"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOSV(t)
			o.publish(t, c.eco, advisory(c.id, c.eco, c.pkg, "1.0.1"))
			r := newRepo(t)
			r.branch2()
			r.write(c.file, c.body)
			r.commit()
			f := probe(r, o).is(KeyBrought)[0]
			require.Equal(t, report.LevelFail, f.Level)
			require.Equal(t, c.file, f.Where)
			require.Contains(t, f.Detail, normalName(c.eco, c.pkg)+" "+c.version+": "+c.id+" (high) It is bad")
			require.Contains(t, f.Fix, "1.0.1 or later")
		})
	}
}

func TestTheWorstVulnerabilitiesOfAPackageAreShown(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	level := func(id, severity, fixed string) string {
		return strings.Replace(advisory(id, npm, "bad", fixed), "HIGH", severity, 1)
	}
	o.publish(t, npm, level("GHSA-1", "LOW", "1.0.1"), level("GHSA-2", "MODERATE", "1.10.0"),
		level("GHSA-3", "HIGH", "1.9.0"), level("GHSA-4", "CRITICAL", "1.0.2"), level("GHSA-5", "LOW", "1.0.1"))
	r := newRepo(t)
	r.branch2()
	r.write("package-lock.json", npmLock("bad@1.0.0"))
	r.commit()
	f := probe(r, o).is(KeyBrought)[0]
	require.Equal(t, "bad 1.0.0: GHSA-4 (critical) It is bad, GHSA-3 (high) It is bad, GHSA-2 (moderate) It is bad, and 2 more.", f.Detail)
	require.Equal(t, 5, f.Count)
	require.Contains(t, f.Fix, "Take bad 1.10.0 or later.")
	o.publish(t, npm, level("GHSA-1", "LOW", "1.0.1"), level("GHSA-2", "LOW", ""))
	require.Contains(t, probe(r, o).is(KeyBrought)[0].Fix, "Not every one of these has a fixed version")
}

// branch2 starts a change from what is already committed.
func (r repo) branch2() { r.git("checkout", "-q", "-b", "change") }

func TestAFixedVersionIsQuiet(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, npm, advisory("GHSA-1", npm, "bad", "1.0.1"))
	r := newRepo(t)
	r.branch2()
	r.write("package-lock.json", npmLock("bad@1.0.1"))
	r.commit()
	probe(r, o).is()
}

// The failure this rule is for: on 2026-12-22 six advisories were published
// about packages nobody had touched, and every open pull request went red.
func TestAnAdvisoryPublishedLaterDoesNotFailAChange(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	r := newRepo(t)
	r.write("package-lock.json", npmLock("old@1.0.0"))
	r.branch()
	r.write("package-lock.json", npmLock("old@1.0.0", "fine@1.0.0"))
	r.commit()
	probe(r, o).is()

	o.publish(t, npm, advisory("GHSA-new", npm, "old", "1.0.1"))
	f := probe(r, o).is(KeyBefore)[0]
	require.Equal(t, report.LevelWarn, f.Level)
	require.Contains(t, f.Detail, "old in package-lock.json (GHSA-new)")
}

func TestMovingBetweenTwoVersionsWithTheSameHoleIsNotBlamed(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, npm, advisory("GHSA-1", npm, "bad", "2.0.0"), advisory("GHSA-2", npm, "worse", "2.0.0"))
	r := newRepo(t)
	r.write("package-lock.json", npmLock("bad@1.0.0"))
	r.branch()
	r.write("package-lock.json", npmLock("bad@1.5.0"))
	r.commit()
	probe(r, o).is(KeyBefore)

	// Another package with a hole, in the same change, is.
	r.write("package-lock.json", npmLock("bad@1.5.0", "worse@1.0.0"))
	r.commit()
	require.Contains(t, probe(r, o).is(KeyBrought, KeyBefore)[0].Detail, "worse 1.0.0")
}

// One advisory often covers several packages of a project. Having one of them is
// no excuse for bringing in another.
func TestAnAdvisoryAboutTwoPackagesIsCountedForEach(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	both := func(name string) string { return advisory("GHSA-1", npm, name, "2.0.0") }
	first, second := both("bad"), both("bad-too")
	entry := strings.Index(second, `"affected":[`) + len(`"affected":[`)
	o.publish(t, npm, strings.Replace(first, `"affected":[`, `"affected":[`+second[entry:strings.LastIndex(second, `],"aliases"`)]+",", 1))
	r := newRepo(t)
	r.write("package-lock.json", npmLock("bad@1.0.0"))
	r.branch()
	r.write("package-lock.json", npmLock("bad@1.0.0", "bad-too@1.0.0"))
	r.commit()
	require.Contains(t, probe(r, o).is(KeyBrought, KeyBefore)[0].Detail, "bad-too 1.0.0")
}

func TestGoingBackToAVulnerableVersionFails(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, npm, advisory("GHSA-1", npm, "bad", "2.0.0"))
	r := newRepo(t)
	r.write("package-lock.json", npmLock("bad@2.0.0"))
	r.branch()
	r.write("package-lock.json", npmLock("bad@1.0.0"))
	r.commit()
	probe(r, o).is(KeyBrought)
}

// A branch that is behind has what its base had when it started.
func TestAFixOnTheBaseBranchIsNotHeldAgainstAnOldBranch(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, npm, advisory("GHSA-1", npm, "bad", "2.0.0"))
	r := newRepo(t)
	r.write("package-lock.json", npmLock("bad@1.0.0"))
	r.branch()
	r.write("other.txt", "x")
	r.commit()
	r.git("checkout", "-q", "main")
	r.write("package-lock.json", npmLock("bad@2.0.0"))
	r.commit()
	r.git("checkout", "-q", "change")
	probe(r, o).is(KeyBefore)
}

func TestAMovedLockfileBringsNothingIn(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, npm, advisory("GHSA-1", npm, "bad", "2.0.0"))
	r := newRepo(t)
	r.write("package-lock.json", npmLock("bad@1.0.0"))
	r.branch()
	r.git("rm", "-q", "package-lock.json")
	r.write("web/pnpm-lock.yaml", "lockfileVersion: '9.0'\npackages:\n  bad@1.0.0:\n    resolution: {}\n")
	r.commit()
	probe(r, o).is(KeyBefore)
}

func TestAPackageAnotherProjectAlreadyHasIsStillBroughtIn(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, npm, advisory("GHSA-1", npm, "bad", "2.0.0"))
	r := newRepo(t)
	r.write("package-lock.json", npmLock("bad@1.0.0"))
	r.branch()
	r.write("web/package-lock.json", npmLock("bad@1.0.0"))
	r.commit()
	require.Equal(t, "web/package-lock.json", probe(r, o).is(KeyBrought, KeyBefore)[0].Where)
}

// Two databases describe one hole, and the versions before and after are each
// covered by a different one of them. It is still the same hole.
func TestOneHoleUnderTwoNamesIsOne(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, pypi,
		advisory("PYSEC-1", pypi, "bad", "3.0", "CVE-1"), advisory("GHSA-1", pypi, "bad", "1.5", "CVE-1"))
	r := newRepo(t)
	r.write("requirements.txt", "bad==1.0\n")
	r.branch()
	r.write("requirements.txt", "bad==2.0\n")
	r.commit()
	probe(r, o).is(KeyBefore)
	r.git("checkout", "-q", "main")
	f := probe(r, o).is(KeyBefore)[0]
	require.Equal(t, 1, f.Count)
	require.Contains(t, f.Detail, "(GHSA-1)")
}

func TestABaseNobodyCanReadBlamesNobody(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, npm, advisory("GHSA-1", npm, "bad", "2.0.0"))
	r := newRepo(t)
	r.branch2()
	r.write("package-lock.json", npmLock("bad@1.0.0"))
	r.commit()
	for _, base := range []func(context.Context) (string, error){
		func(context.Context) (string, error) { return "", errors.New("no base branch") },
		func(context.Context) (string, error) { return "origin/gone", nil },
	} {
		f := probe(r, o, func(f *family, _ *report.Policy) { f.opts.Base = base }).is(KeyNotChecked)[0]
		require.Equal(t, report.LevelWarn, f.Level)
		require.Contains(t, f.Detail, "bad in package-lock.json (GHSA-1)")
		require.Contains(t, f.Title, "not known since when")
	}
}

// A lockfile set aside, and one that cannot be read, are still in the repository.
// Neither was removed, so neither excuses a package that a new lockfile has.
func TestALockfileThatIsStillHereExcusesNothing(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ file, now string }{
		"set aside":            {"tools/testdata/package-lock.json", npmLock("bad@1.0.0")},
		"no longer a lockfile": {"old/package-lock.json", "<<<<<<< HEAD"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOSV(t)
			o.publish(t, npm, advisory("GHSA-1", npm, "bad", "2.0.0"))
			r := newRepo(t)
			r.write(c.file, npmLock("bad@1.0.0"))
			r.branch()
			r.write(c.file, c.now)
			r.write("web/package-lock.json", npmLock("bad@1.0.0"))
			r.commit()
			require.Equal(t, KeyBrought, report.PolicyKey(probe(r, o).findings[0].Rule))
		})
	}
	// Removing the one that was set aside is no excuse either.
	o := newOSV(t)
	o.publish(t, npm, advisory("GHSA-1", npm, "bad", "2.0.0"))
	r := newRepo(t)
	r.write("testdata/package-lock.json", npmLock("bad@1.0.0"))
	r.branch()
	r.git("rm", "-q", "testdata/package-lock.json")
	r.write("package-lock.json", npmLock("bad@1.0.0"))
	r.commit()
	probe(r, o).is(KeyBrought)
}

// One lockfile nobody can read on the base costs only its own packages an
// answer. It used to file every vulnerability of the change as an old one.
func TestABadLockfileOnTheBaseExcusesNothingElse(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, npm, advisory("GHSA-1", npm, "bad", "2.0.0"))
	r := newRepo(t)
	r.write("a/package-lock.json", "<<<<<<< HEAD")
	r.write("b/package-lock.json", npmLock("fine@1.0.0"))
	r.branch()
	r.write("a/package-lock.json", npmLock("bad@1.0.0"))
	r.write("b/package-lock.json", npmLock("fine@1.0.0", "bad@1.0.0"))
	r.commit()
	f := probe(r, o).is(KeyBrought, KeyNotChecked)
	require.Equal(t, "b/package-lock.json", f[0].Where)
	require.Equal(t, 1, f[1].Count)
	require.Equal(t, "a/package-lock.json", f[1].Where)
	require.Contains(t, f[1].Detail, "could not be compared with the base")
	require.Contains(t, f[1].Detail, "a/package-lock.json could not be read there")
}

// The new lockfile may be the unreadable one, moved. Nobody can say.
func TestAMovedLockfileThatCouldNotBeReadLeavesTheAnswerOpen(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, npm, advisory("GHSA-1", npm, "bad", "2.0.0"))
	o.publish(t, golang, advisory("GO-1", golang, "example.com/bad", "2.0.0"))
	r := newRepo(t)
	r.write("package-lock.json", "<<<<<<< HEAD")
	r.branch()
	r.git("rm", "-q", "package-lock.json")
	r.write("web/package-lock.json", npmLock("bad@1.0.0"))
	r.write("go.mod", "module m\ngo 1.26\nrequire example.com/bad v1.0.0\n")
	r.commit()
	f := probe(r, o).is(KeyBrought, KeyNotChecked)
	require.Equal(t, "go.mod", f[0].Where, "an npm lockfile says nothing about a Go one")
	require.Contains(t, f[1].Detail, "package-lock.json, which the change removes, could not be read there")
}

func TestALinkIsNotFollowed(t *testing.T) {
	t.Parallel()
	const secret = "hunter2-from-outside"
	outside := filepath.Join(t.TempDir(), "outside")
	for _, file := range []string{acceptedFile, "web/package-lock.json", "requirements.txt"} {
		for _, body := range []string{"allow: " + secret, accept("GHSA-1", "bad", "2026-12-22", secret), secret + ">=1\n-r " + secret} {
			require.NoError(t, os.WriteFile(outside, []byte(body), 0o600))
			o := newOSV(t)
			o.publish(t, npm, advisory("GHSA-1", npm, "bad", "2.0.0"))
			r := newRepo(t)
			r.branch2()
			r.write("package-lock.json", npmLock("bad@1.0.0"))
			r.write("web/x", "x")
			require.NoError(t, os.Symlink(outside, filepath.Join(r.dir, filepath.FromSlash(file))))
			r.commit()
			out := probe(r, o)
			f := out.is(KeyBrought, KeyNotChecked)
			require.Contains(t, f[1].Detail, file)
			require.Contains(t, f[1].Detail, "it is a link, or not a regular file")
			require.NotContains(t, fmt.Sprint(out.findings, out.notes), secret)
		}
	}
}

func TestWhatADecoderSaysIsNotRepeated(t *testing.T) {
	t.Parallel()
	const secret = "hunter2"
	o := newOSV(t)
	r := newRepo(t)
	r.branch2()
	r.write(acceptedFile, "allow: "+secret+"\n")
	r.write("pnpm-lock.yaml", "lockfileVersion: '9.0'\npackages: "+secret+"\n")
	r.write("go.mod", "module m\n"+secret+" x\n")
	r.commit()
	f := probe(r, o).is(KeyNotChecked)[0]
	require.Equal(t, 3, f.Count, f.Detail)
	require.NotContains(t, f.Detail, secret)
}

func TestAFileTooLargeIsNotReadInPart(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a"), []byte("12345"), 0o600))
	_, err := readRegular(dir, "a", 4)
	require.ErrorContains(t, err, "larger than")
	body, err := readRegular(dir, "a", 5)
	require.NoError(t, err)
	require.Equal(t, "12345", string(body))

	o := newOSV(t)
	o.publish(t, npm, advisory("GHSA-1", npm, "bad", "2.0.0"))
	r := newRepo(t)
	r.branch2()
	r.write("package-lock.json", npmLock("bad@1.0.0"))
	r.write(acceptedFile, accept("GHSA-1", "bad", "2026-12-22", "x")+"#"+strings.Repeat("x", maxAccepted))
	r.commit()
	require.Contains(t, probe(r, o).is(KeyBrought, KeyNotChecked)[1].Detail, "larger than 1 MB")
}

func TestARequirementsFileLeadsToTheOthers(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, pypi, advisory("PYSEC-1", pypi, "bad", "2.0"))
	for name, line := range map[string]string{
		"short": "-r deps/base.in", "joined": "-rdeps/base.in", "long": "--requirement deps/base.in",
		"equals": "--requirement=deps/base.in  # why", "constraint": "-c deps/base.in", "quoted": `-r "deps/base.in"`,
	} {
		r := newRepo(t)
		r.branch2()
		r.write("requirements.txt", line+"\n")
		r.write("deps/base.in", "-r ../more/more.in\n")
		r.write("more/more.in", "bad==1.0\n-r ../requirements.txt\n")
		r.commit()
		f := probe(r, o).is(KeyBrought)[0]
		require.Equal(t, "more/more.in", f.Where, name)
		require.Equal(t, 1, f.Count, "each file is read once")
	}
}

func TestARequirementsFileThatIsNotHereIsNotChecked(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"missing.in", "../outside.in", "/deps/here.in", "https://example.com/r.txt", "untracked.in"} {
		r := newRepo(t)
		r.branch2()
		r.write("requirements.txt", "-r "+name+"\n")
		r.write("deps/here.in", "fine==1.0\n")
		r.commit()
		r.write("untracked.in", "bad==1.0\n")
		detail := probe(r, newOSV(t)).is(KeyNotChecked)[0].Detail
		if name == "https://example.com/r.txt" {
			require.NotContains(t, detail, "/r.txt")
			name = "example.com"
		}
		require.Contains(t, detail, "requirements.txt names, "+name)
	}
}

// The file was here before the change, and nothing installed from it.
func TestARequirementsFileTheChangeStartsToUseIsBroughtIn(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, pypi, advisory("PYSEC-1", pypi, "bad", "2.0"))
	r := newRepo(t)
	r.write("requirements.txt", "fine==1.0\n")
	r.write("deps/extra.in", "bad==1.0\n")
	r.branch()
	r.write("requirements.txt", "fine==1.0\n-r deps/extra.in\n")
	r.commit()
	probe(r, o).is(KeyBrought)
	r.git("checkout", "-q", "-B", "main")
	probe(r, o).is(KeyBefore)
}

func TestADatabaseThatCannotBeReadIsNoPassAndNoFailure(t *testing.T) {
	t.Parallel()
	for name, before := range map[string]func(http.ResponseWriter, *http.Request) bool{
		"it answers with an error": func(w http.ResponseWriter, _ *http.Request) bool {
			w.WriteHeader(http.StatusServiceUnavailable)
			return true
		},
		"it hangs up": func(http.ResponseWriter, *http.Request) bool { panic(http.ErrAbortHandler) },
		"it sends a page and ignores the range": func(w http.ResponseWriter, _ *http.Request) bool {
			_, _ = w.Write([]byte("<html>sign in to the network</html>"))
			return true
		},
		"it sends something that is no zip file": func(w http.ResponseWriter, _ *http.Request) bool {
			w.Header().Set("Content-Range", "bytes 0-0/1")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte("x"))
			return true
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOSV(t)
			o.before = before
			r := newRepo(t)
			r.branch2()
			r.write("package-lock.json", npmLock("bad@1.0.0"))
			r.commit()
			f := probe(r, o).is(KeyNotChecked)[0]
			require.Equal(t, report.LevelWarn, f.Level)
			require.Contains(t, f.Detail, "the 1 npm package, because the vulnerability database could not be re")
		})
	}
}

// Whatever was not looked at stops the report from saying ready to merge. Only
// what a run in good order says too may go in the note.
func TestWhatNobodyLookedAtIsNeverReadyToMerge(t *testing.T) {
	t.Parallel()
	unreachable := func(f *family, _ *report.Policy) { f.url += "/gone" }
	noBase := func(f *family, _ *report.Policy) {
		f.opts.Base = func(context.Context) (string, error) { return "", errors.New("no base") }
	}
	for name, c := range map[string]struct {
		file, body string
		key        report.PolicyKey
		alter      func(*family, *report.Policy)
	}{
		"the database":                {"package-lock.json", npmLock("fine@1.0.0"), KeyNotChecked, unreachable},
		"the base":                    {"package-lock.json", npmLock("bad@1.0.0"), KeyNotChecked, noBase},
		"a lockfile":                  {"package-lock.json", "<<<<<<< HEAD", KeyNotChecked, nil},
		"a version":                   {"package-lock.json", npmLock("fine@latest"), KeyNotChecked, nil},
		"an address of another":       {"yarn.lock", "# yarn lockfile v1\n\nfine@1:\n  version \"1.0.0\"\n  resolved \"https://r.example/x/-/x-1.0.0.tgz\"\n", KeyNotChecked, nil},
		"a file that is named":        {"requirements.txt", "-r gone.txt\n", KeyNotChecked, nil},
		"the accepted list":           {acceptedFile, "allow: x", KeyNotChecked, nil},
		"a package from git":          {"requirements.txt", "git+https://github.com/x/y\n", KeyNotCovered, nil},
		"a package without a version": {"requirements.txt", "loose>=1\n", KeyNotCovered, nil},
		"modules an old go.mod omits": {"go.mod", "module m\ngo 1.16\nrequire example.com/x v1.0.0\n", KeyNotCovered, nil},
		"a folder outside":            {"go.mod", "module m\ngo 1.26\nrequire example.com/x v1.0.0\nreplace example.com/x => ../x\n", KeyNotCovered, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOSV(t)
			o.publish(t, npm, advisory("GHSA-1", npm, "bad", "2.0.0"))
			r := newRepo(t)
			r.branch2()
			r.write(c.file, c.body)
			r.commit()
			var alter []func(*family, *report.Policy)
			if c.alter != nil {
				alter = append(alter, c.alter)
			}
			out := probe(r, o, alter...)
			f := out.is(c.key)[0]
			require.True(t, f.NotChecked)
			require.Equal(t, report.LevelWarn, f.Level)
			require.Contains(t, out.markdown(), "Could not tell if this is ready to merge")
		})
	}
}

// A project with one package from git would never be ready again if what was
// there before held it up. What the change adds or alters does.
func TestOnlyWhatTheChangeTouchesHoldsItUp(t *testing.T) {
	t.Parallel()
	const git = "git+https://github.com/x/y@"
	for name, c := range map[string]struct {
		file, before, now string
		holds             string
	}{
		"git, untouched":            {"requirements.txt", git + "1\nfine==1.0\n", git + "1\nfine==1.1\n", ""},
		"git, another commit":       {"requirements.txt", git + "1\n", git + "2\n", "1 package in requirements.txt from git"},
		"git, one more":             {"requirements.txt", git + "1\n", git + "1\ngit+https://github.com/x/z\n", "1 package in requirements.txt from git"},
		"no version, untouched":     {"requirements.txt", "loose>=1\n", "loose>=1\nfine==1.0\n", ""},
		"no version, another range": {"requirements.txt", "loose>=1\n", "loose>=2\n", "1 package in requirements.txt without"},
		"npm, another commit":       {"package-lock.json", npmFrom("git+ssh://git@github.com/x/y.git#1"), npmFrom("git+ssh://git@github.com/x/y.git#2"), "from git"},
		"npm, untouched":            {"package-lock.json", npmFrom("git+ssh://git@github.com/x/y.git#1"), " " + npmFrom("git+ssh://git@github.com/x/y.git#1"), ""},
		"an old go.mod, untouched":  {"go.mod", "module m\ngo 1.16\nrequire example.com/x v1.0.0\n", "module m\ngo 1.16\nrequire example.com/x v1.0.0 // note\n", ""},
		"an old go.mod, one more":   {"go.mod", "module m\ngo 1.16\nrequire example.com/x v1.0.0\n", "module m\ngo 1.16\nrequire example.com/x v1.0.0\nrequire example.com/y v1.0.0\n", "before 1.17"},
		"go.work, untouched":        {"go.work", "go 1.26\nuse .\nreplace example.com/x => ./x\n", "go 1.26\nuse .\n\nreplace example.com/x => ./x\n", ""},
		"go.work, a replacement":    {"go.work", "go 1.26\nuse .\n", "go 1.26\nuse .\nreplace example.com/x => example.com/y v1.0.0\n", "go.work, because it replaces modules"},
		"broken on the base":        {"requirements.txt", "-r 'x\n", git + "1\n", "1 package in requirements.txt from git"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			r.write(c.file, c.before)
			r.branch()
			r.write(c.file, c.now)
			r.commit()
			out := probe(r, newOSV(t))
			if c.holds != "" {
				require.Contains(t, out.is(KeyNotCovered)[0].Detail, c.holds)
				require.Contains(t, out.markdown(), "Could not tell")
				return
			}
			out.is()
			require.Contains(t, out.notes[0], "1 entry that no advisory can be matched with")
			require.Contains(t, out.markdown(), "Ready to merge")
		})
	}
}

func npmFrom(address string) string {
	return fmt.Sprintf(`{"lockfileVersion":3,"packages":{"node_modules/y":{"version":"1.0.0","resolved":%q}}}`, address)
}

func TestAMovedPackageFromGitWasThereBefore(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.write("requirements.txt", "git+https://github.com/x/y\n")
	r.branch()
	r.git("rm", "-q", "requirements.txt")
	r.write("api/requirements.txt", "git+https://github.com/x/y\n")
	r.commit()
	probe(r, newOSV(t)).is()
}

// A marker can be one that is never true. Then nothing is pinned.
func TestAPinWithAMarkerDoesNotAnswerForALooseName(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.branch2()
	r.write("requirements.txt", "foo\nfoo==1.0; python_version<\"2\"\n")
	r.commit()
	probe(r, newOSV(t)).is(KeyNotCovered)
	r.write("requirements.txt", "foo\nfoo==1.0\n")
	probe(r, newOSV(t)).is()
}

// What stands behind -r is a requirements file, whatever it is called.
func TestARequirementsFileWithTheNameOfAnother(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, pypi, advisory("PYSEC-1", pypi, "bad", "2.0"))
	r := newRepo(t)
	r.branch2()
	r.write("requirements.txt", "-r yarn.lock\n-r poetry.lock\n")
	r.write("yarn.lock", "bad==1.0\n")
	r.write("poetry.lock", "bad==1.0\n")
	r.commit()
	f := probe(r, o).is(KeyBrought, KeyBrought, KeyNotChecked)
	require.ElementsMatch(t, []string{"yarn.lock", "poetry.lock"}, []string{f[0].Where, f[1].Where})
	require.Equal(t, 2, f[2].Count, "neither is a lockfile of its own kind")
}

// Each bound ends in a file that was not read, and the report says which.
func TestABoundIsNeverSilent(t *testing.T) {
	t.Parallel()
	nested := strings.Repeat(`{"version":"1.0.0","dependencies":{"a":`, 60) + "{}" + strings.Repeat("}}", 60)
	var keys strings.Builder
	keys.WriteString("lockfileVersion: '9.0'\npackages:\n")
	for i := range 40_000 {
		fmt.Fprintf(&keys, "  a%d@1.0.0: {}\n", i)
	}
	for name, c := range map[string]struct {
		files map[string]string
		says  string
	}{
		"size":               {map[string]string{"package-lock.json": npmLock("bad@1.0.0") + strings.Repeat(" ", maxLockfile)}, "larger than 16 MB"},
		"packages":           {map[string]string{"requirements.txt": strings.Repeat("bad==1.0\n", maxPackages+1)}, "more than 100000 packages"},
		"packages in npm 6":  {map[string]string{"package-lock.json": `{"lockfileVersion":1,"dependencies":{"a":` + nested + `}}`}, "nested more than 30 deep"},
		"keys in YAML":       {map[string]string{"pnpm-lock.yaml": keys.String()}, "too many keys"},
		"parts in TOML":      {map[string]string{"uv.lock": "a" + strings.Repeat(".a", 1_000_000) + " = 1"}, "more than 12 parts"},
		"go.mod":             {map[string]string{"go.mod": "module m\n" + strings.Repeat("//\n", 1<<20)}, "larger than 2 MB"},
		"files that include": {includes(pip.MaxFiles + 2), "more than 100 others"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			r.branch2()
			for file, body := range c.files {
				r.write(file, body)
			}
			r.commit()
			out := probe(r, newOSV(t))
			require.Contains(t, out.is(KeyNotChecked)[0].Detail, c.says)
			require.Contains(t, out.markdown(), "Could not tell")
		})
	}
}

// includes is a chain of files, each naming the next.
func includes(n int) map[string]string {
	files := map[string]string{"requirements.txt": "-r 1.in\n"}
	for i := 1; i <= n; i++ {
		files[fmt.Sprintf("%d.in", i)] = fmt.Sprintf("-r %d.in\n", i%n+1)
	}
	return files
}

// Files that name each other end, and each is read once.
func TestRequirementsFilesInACircle(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.branch2()
	for file, body := range includes(pip.MaxFiles) {
		r.write(file, body)
	}
	r.commit()
	probe(r, newOSV(t)).is()
}

// A connection that is slow, silent or cut costs the run a few seconds and is
// never a pass.
func TestASlowConnectionIsNoPassAndCostsLittle(t *testing.T) {
	t.Parallel()
	require.LessOrEqual(t, patience, 10*time.Second)
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = silent.Close() })
	late := func(_ http.ResponseWriter, r *http.Request) bool {
		<-r.Context().Done()
		return true
	}
	half := func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Range") == "bytes=0-0" {
			return false
		}
		w.Header().Set("Content-Length", "1000")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte("PK"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		return true
	}
	for name, c := range map[string]struct {
		before func(http.ResponseWriter, *http.Request) bool
		url    string
	}{
		"it answers late":        {before: late},
		"half an answer":         {before: half},
		"nobody answers at all":  {url: "http://" + silent.Addr().String()},
		"there is no such place": {url: "http://127.0.0.1:1"},
	} {
		t.Run(name, func(t *testing.T) {
			o := newOSV(t)
			o.before = c.before
			r := newRepo(t)
			r.branch2()
			r.write("package-lock.json", npmLock("bad@1.0.0"))
			r.write("go.mod", "module m\ngo 1.26\nrequire example.com/x v1.0.0\n")
			r.commit()
			start := time.Now()
			out := probe(r, o, func(f *family, _ *report.Policy) {
				f.patience = time.Second
				f.client = &http.Client{Transport: airgap.Transport(airgap.SiteAdvisories)}
				if c.url != "" {
					f.url = c.url
				}
			})
			require.Less(t, time.Since(start), 4*time.Second)
			f := out.is(KeyNotChecked)[0]
			require.Contains(t, f.Detail, "the 1 Go package, because the vulnerability database could not be reached")
			require.Contains(t, f.Detail, "the 1 npm package, because")
			require.Contains(t, out.markdown(), "Could not tell")
		})
	}
}

// A constraints file names the version of what another file asks for, and asks
// for nothing itself.
func TestAConstraintAnswersForALooseName(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, pypi, advisory("PYSEC-1", pypi, "bad", "2.0"))
	r := newRepo(t)
	r.branch2()
	r.write("requirements.txt", "bad\n-c limits.in\n")
	r.write("limits.in", "bad==1.0\nunused<2\n")
	r.commit()
	probe(r, o).is(KeyBrought)
	r.write("requirements.txt", "bad\nother\n-c limits.in\n")
	require.Contains(t, probe(r, o).is(KeyBrought, KeyNotCovered)[1].Detail, "1 package in requirements.txt")
}

func TestAFolderOfTheProjectIsItsOwnCode(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.branch2()
	r.write("tools/go.mod", "module m\ngo 1.26\nrequire example.com/x v1.0.0\nreplace example.com/x => ../engine\n")
	r.commit()
	probe(r, newOSV(t)).is()
}

// The name of a folder is somebody's text, and it can hold a line break.
func TestAPathCannotWriteIntoTheReport(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no such names")
	}
	o := newOSV(t)
	o.publish(t, npm, advisory("GHSA-1", npm, "bad", "2.0.0"))
	r := newRepo(t)
	r.branch2()
	r.write("a\n### Ready to merge\n`@x`/package-lock.json", npmLock("bad@1.0.0"))
	r.commit()
	out := probe(r, o)
	require.Equal(t, `"a\n### Ready to merge\n`+"`@x`"+`/package-lock.json"`, out.is(KeyBrought)[0].Where)
	require.NotContains(t, out.markdown(), "\n### Ready")
}

// The index arrives and the records do not. That is a database that could not be
// reached, and not a number of odd records in one that was.
func TestAConnectionLostHalfwayIsNotManyBadRecords(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publishAfter(t, npm, 10*blockSize, advisory("GHSA-1", npm, "bad", "2.0.0"), advisory("GHSA-2", npm, "bad", "2.0.0"))
	o.before = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Range") != fmt.Sprintf("bytes=0-%d", blockSize-1) {
			return false
		}
		w.WriteHeader(http.StatusBadGateway)
		return true
	}
	r := newRepo(t)
	r.branch2()
	r.write("package-lock.json", npmLock("bad@1.0.0"))
	r.commit()
	f := probe(r, o).is(KeyNotChecked)[0]
	require.Contains(t, f.Detail, "could not be reached: it answered 502")
	require.NotContains(t, f.Detail, "advisories in the npm database")
}

// One ecosystem that cannot be read does not hide what another one holds.
func TestWhatCouldBeReadIsStillReported(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, npm, advisory("GHSA-1", npm, "bad", "2.0.0"), `{"id": 7`)
	delete(o.files, "/Go/all.zip")
	r := newRepo(t)
	r.branch2()
	r.write("package-lock.json", npmLock("bad@1.0.0", "odd@latest"))
	r.write("go.mod", "module m\ngo 1.26\nrequire example.com/x v1.0.0\n")
	r.write("web/yarn.lock", "<<<<<<< HEAD")
	r.commit()
	f := probe(r, o).is(KeyBrought, KeyNotChecked)[1]
	for _, want := range []string{"the 1 Go package", "web/yarn.lock", "1 advisory in the npm database", "1 package in package-lock.json"} {
		require.Contains(t, f.Detail, want)
	}
}

func TestADatabaseWithoutAdvisoriesIsNotAPass(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, npm)
	r := newRepo(t)
	r.branch2()
	r.write("package-lock.json", npmLock("bad@1.0.0"))
	r.commit()
	require.Contains(t, probe(r, o).is(KeyNotChecked)[0].Detail, "held no advisories")
}

func TestNoPackageNameLeavesTheMachine(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	r := newRepo(t)
	r.branch2()
	r.write("package-lock.json", npmLock("@acme/secret-project@1.0.0"))
	r.write("go.mod", "module github.com/acme/secret-app\ngo 1.26\nrequire github.com/acme/secret-lib v1.0.0\n")
	r.write("requirements.txt", "acme-secret-models==1.0\n")
	r.commit()
	probe(r, o).is()
	require.GreaterOrEqual(t, len(o.seen), 3)
	for _, request := range o.seen {
		require.NotContains(t, strings.ToLower(request), "secret")
		require.NotContains(t, strings.ToLower(request), "acme")
		require.True(t, strings.HasPrefix(request, "GET/"), request)
	}
}

func TestTheMalwareRecordsAreNotTransferred(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publishAfter(t, npm, 10*blockSize, advisory("GHSA-1", npm, "bad", "2.0.0"))
	r := newRepo(t)
	r.branch2()
	r.write("package-lock.json", npmLock("bad@1.0.0"))
	r.commit()
	probe(r, o).is(KeyBrought)
	require.LessOrEqual(t, o.sent, 3*blockSize+1)
}

// OSV replaces the file every hour. Two halves of two files are not a file.
func TestADatabaseReplacedWhileItIsReadIsReadAgain(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, npm, advisory("GHSA-1", npm, "old", "2.0.0"))
	calls := 0
	o.before = func(http.ResponseWriter, *http.Request) bool {
		if calls++; calls == 2 {
			o.publish(t, npm, advisory("GHSA-1", npm, "old", "2.0.0"), advisory("GHSA-2", npm, "bad", "2.0.0"))
		}
		return false
	}
	r := newRepo(t)
	r.branch2()
	r.write("package-lock.json", npmLock("bad@1.0.0"))
	r.commit()
	probe(r, o).is(KeyBrought)
	require.Greater(t, calls, 2)
}

func TestAnAnswerCutShortIsAskedForAgain(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, npm, advisory("GHSA-1", npm, "bad", "2.0.0"))
	calls := 0
	o.before = func(w http.ResponseWriter, _ *http.Request) bool {
		if calls++; calls != 2 {
			return false
		}
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte("PK"))
		return true
	}
	r := newRepo(t)
	r.branch2()
	r.write("package-lock.json", npmLock("bad@1.0.0"))
	r.commit()
	probe(r, o).is(KeyBrought)
}

func accept(id, pkg, expires, reason string) string {
	return fmt.Sprintf("allow:\n  - id: %s\n    package: %q\n    expires: %s\n    reason: %q\n", id, pkg, expires, reason)
}

func TestAcceptingAnAdvisory(t *testing.T) {
	t.Parallel()
	good := accept("GHSA-1", "bad", "2026-12-22", "We never call it.")
	for name, c := range map[string]struct {
		before, now string
		want        []report.PolicyKey
		says        string
	}{
		"nothing accepted":           {"", "", []report.PolicyKey{KeyBrought}, "GHSA-1"},
		"accepted before the change": {good, good, nil, ""},
		"accepted by the change":     {"", good, []report.PolicyKey{KeyAccepted}, "GHSA-1 in bad until 2026-12-22, because We never call it."},
		"by its other name":          {accept("CVE-1", "bad", "2026-12-22", "x"), accept("CVE-1", "bad", "2026-12-22", "x"), nil, ""},
		"extended by the change":     {accept("GHSA-1", "bad", "2026-12-01", "x"), good, []report.PolicyKey{KeyAccepted}, "until 2026-12-22"},
		"the date has passed":        {"", accept("GHSA-1", "bad", "2026-12-21", "x"), []report.PolicyKey{KeyBrought}, "GHSA-1"},
		"another package":            {"", accept("GHSA-1", "fine", "2026-12-22", "x"), []report.PolicyKey{KeyBrought, KeyAccepted}, "GHSA-1"},
		"another advisory":           {"", accept("GHSA-2", "bad", "2026-12-22", "x"), []report.PolicyKey{KeyBrought, KeyAccepted}, "GHSA-1"},
		"no reason":                  {"", accept("GHSA-1", "bad", "2026-12-22", " "), []report.PolicyKey{KeyBrought, KeyNotChecked}, "GHSA-1"},
		"no end date":                {"", accept("GHSA-1", "bad", "never", "x"), []report.PolicyKey{KeyBrought, KeyNotChecked}, "GHSA-1"},
		"a field nobody knows":       {"", good + "    until: x\n", []report.PolicyKey{KeyBrought, KeyNotChecked}, "GHSA-1"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOSV(t)
			o.publish(t, npm, advisory("GHSA-1", npm, "bad", "2.0.0", "CVE-1"))
			r := newRepo(t)
			r.write("x", "x")
			if c.before != "" {
				r.write(acceptedFile, c.before)
			}
			r.branch()
			if c.now != "" {
				r.write(acceptedFile, c.now)
			}
			r.write("package-lock.json", npmLock("bad@1.0.0"))
			r.commit()
			out := probe(r, o)
			got := out.is(c.want...)
			if c.says != "" {
				require.Contains(t, got[0].Detail, c.says)
			}
			if len(c.want) == 0 {
				require.Equal(t, []string{"Known vulnerabilities: 1 accepted in " + acceptedFile + "."}, out.notes)
			}
		})
	}
}

func TestWhatThisCheckNeverReadsIsNoted(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, npm, advisory("GHSA-1", npm, "bad", "2.0.0"))
	r := newRepo(t)
	r.branch2()
	r.write("tools/testdata/package-lock.json", npmLock("bad@1.0.0"))
	r.write("Cargo.lock", "x")
	r.commit()
	out := probe(r, o)
	out.is()
	require.Len(t, out.notes, 1)
	require.Contains(t, out.notes[0], "not looked for in Cargo.lock, because this check cannot read that kind")
	require.Contains(t, out.notes[0], "tools/testdata/package-lock.json")
	require.Contains(t, out.markdown(), "Ready to merge")
}

func TestARepositoryWithoutLockfilesAsksNobody(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	probe(newRepo(t), o).is()
	require.Empty(t, o.seen)
}

func TestAFolderGitDoesNotKnowIsNotAPass(t *testing.T) {
	t.Parallel()
	probe(repo{t: t, dir: t.TempDir()}, newOSV(t)).is(KeyNotChecked)
}

func TestThePolicyDecides(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, npm, advisory("GHSA-1", npm, "bad", "2.0.0"))
	r := newRepo(t)
	r.branch2()
	r.write("package-lock.json", npmLock("bad@1.0.0"))
	r.commit()
	set := func(l report.Level) func(*family, *report.Policy) {
		return func(_ *family, p *report.Policy) { p.Security[KeyBrought] = l }
	}
	require.Equal(t, report.LevelWarn, probe(r, o, set(report.LevelWarn)).is(KeyBrought)[0].Level)
	probe(r, o, set(report.LevelIgnore)).is()
}

func TestTheKeysAreTheOnesTheGateKnows(t *testing.T) {
	t.Parallel()
	f := New(".", Options{})
	reg := security.NewRegistry()
	reg.Register(f)
	require.Len(t, reg.Keys(), 5)
	for _, k := range reg.Keys() {
		require.Equal(t, Name, security.FamilyOf(string(k.Key)))
		require.Equal(t, report.ExitPolicyDenial, k.Exit)
		require.NotEmpty(t, k.Title)
	}
}

// Not parallel: the seal is one switch for the whole process.
func TestAnAirGappedRunSaysItCouldNotLook(t *testing.T) {
	airgap.Seal("this is a test")
	t.Cleanup(airgap.Reset)
	r := newRepo(t)
	r.branch2()
	r.write("package-lock.json", npmLock("bad@1.0.0"))
	r.commit()
	// The real address: loopback is always allowed.
	f := probe(r, newOSV(t), func(f *family, _ *report.Policy) { f.url = databaseURL }).is(KeyNotChecked)[0]
	require.Equal(t, report.LevelWarn, f.Level)
	require.Contains(t, f.Detail, "air gapped")
	refused := airgap.Refusals()
	require.NotEmpty(t, refused)
	require.Equal(t, airgap.SiteAdvisories, refused[0].Site)
}
