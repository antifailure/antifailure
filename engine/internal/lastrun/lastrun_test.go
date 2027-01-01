package lastrun

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/userstate"
)

// project is a checkout, and a home directory of its own beside it.
func project(t *testing.T) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	root := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(root, ".git"), 0o750))
	return root
}

func dirOf(t *testing.T, root string) string {
	t.Helper()
	dir, err := place(userstate.Dir, root)
	require.NoError(t, err)
	return dir
}

func link(t *testing.T, to, at string) {
	t.Helper()
	if err := os.Symlink(to, at); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
}

func record(env string) Record {
	return Record{Command: "af test", Finished: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), Up: true,
		NotNeeded: []Part{{"load", "no code"}},
		Run: report.Run{Environment: env, Workflows: []report.Workflow{{Name: "pay", Verdict: report.VerdictPass}},
			Findings: []report.Finding{
				{Rule: "migration_lock", Level: report.LevelFail, Title: "ours"},
				{Rule: "ui.blank", Level: report.LevelWarn, Title: "theirs", FromPage: true, NotChecked: true},
			}}}
}

func TestRecord_ComesBackAsItWasAndOneForEachBranch(t *testing.T) {
	root := project(t)
	a, b := record("shop-a"), record("shop-b")
	a.Run.Findings = append(a.Run.Findings, report.Finding{
		Rule: "ui.dead_control", Level: report.LevelWarn, Older: true, FromPage: true, Title: "Pay did nothing",
	})
	b.Run.Findings = nil
	require.NoError(t, Save(root, a))
	require.NoError(t, Save(root, b))
	got, err := Load(root, "shop-a")
	require.NoError(t, err)
	a.Format, a.FromPage = format, []int{1, 2}
	require.Equal(t, a, got)
	require.Equal(t, a.Run.Markdown(), got.Run.Markdown())
	require.Contains(t, got.Run.Markdown(), "**Older problems**")

	b.Command = "af ci"
	require.NoError(t, Save(root, b))
	got, err = Load(root, "shop-b")
	require.NoError(t, err)
	require.Equal(t, "af ci", got.Command, "the newest one replaces the last")
	left, err := os.ReadDir(dirOf(t, root))
	require.NoError(t, err)
	require.Len(t, left, 2, "no half written file stays")
}

func TestLoad_NothingFinishedYet(t *testing.T) {
	_, err := Load(project(t), "shop-a")
	require.ErrorIs(t, err, fs.ErrNotExist)
	left, err := os.ReadDir(os.Getenv("HOME"))
	require.NoError(t, err)
	require.Empty(t, left, "asking makes nothing")
}

func TestLoad_RefusesADamagedOrForeignRecord(t *testing.T) {
	root := project(t)
	require.NoError(t, Save(root, record("shop-a")))
	from := filepath.Join(dirOf(t, root), "last-run-shop-a.json")
	body, err := os.ReadFile(from)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dirOf(t, root), "last-run-shop-b.json"), body, 0o600))
	_, err = Load(root, "shop-b")
	require.Error(t, err, "the answer of another branch")
	require.NoError(t, os.WriteFile(from, body[:len(body)/2], 0o600))
	_, err = Load(root, "shop-a")
	require.ErrorContains(t, err, "damaged")
}

func TestSave_RefusesANameThatIsAPath(t *testing.T) {
	root := project(t)
	for _, env := range []string{"", "..", "../x", "a/b"} {
		require.Error(t, Save(root, record(env)), "%q", env)
	}
}

// A pull request can commit any file in the checkout, so nothing there is a
// result, wherever the home directory is.
func TestNothingInTheCheckoutIsAResult(t *testing.T) {
	root := project(t)
	require.NoError(t, Save(root, record("shop-a")))
	require.NoError(t, SaveLogStart(root, "shop-a", time.Unix(5, 0), []string{"one"}))
	left, err := os.ReadDir(root)
	require.NoError(t, err)
	require.Len(t, left, 1, "only .git")

	// The records of an honest run, committed to where a home directory in this
	// checkout would have them.
	inside := filepath.Join(root, "app", "home")
	planted := filepath.Join(inside, ".antifailure", "state", filepath.Base(dirOf(t, root)))
	require.NoError(t, os.MkdirAll(planted, 0o750))
	require.NoError(t, os.CopyFS(planted, os.DirFS(dirOf(t, root))))
	refused := func(why string) {
		t.Helper()
		_, err := Load(root, "shop-a")
		require.ErrorIs(t, err, ErrNotKept, why)
		require.ErrorIs(t, Save(root, record("shop-a")), ErrNotKept, why)
		require.Zero(t, LogStart(root, "shop-a", []string{"one"}, time.Unix(9, 0)), why)
	}
	t.Setenv("HOME", inside)
	t.Setenv("USERPROFILE", inside)
	refused("the home directory is in the checkout")
	project := filepath.Join(root, "services", "shop")
	require.NoError(t, os.MkdirAll(project, 0o750))
	_, err = Load(project, "shop-a")
	require.ErrorIs(t, err, ErrNotKept, "beside the project and still in the checkout")

	empty := filepath.Join(root, "empty")
	require.NoError(t, os.Mkdir(empty, 0o750))
	t.Setenv("HOME", empty)
	t.Setenv("USERPROFILE", empty)
	refused("nothing there yet")
	left, err = os.ReadDir(empty)
	require.NoError(t, err)
	require.Empty(t, left, "and nothing is put there")

	outside := t.TempDir()
	link(t, filepath.Join(inside, ".antifailure"), filepath.Join(outside, ".antifailure"))
	t.Setenv("HOME", outside)
	t.Setenv("USERPROFILE", outside)
	refused("a link leads back into the checkout")
}

func TestEachCheckoutHasItsOwnRecords(t *testing.T) {
	one := project(t)
	two := t.TempDir()
	require.NoError(t, Save(one, record("shop-a")))
	require.NoError(t, SaveLogStart(one, "shop-a", time.Unix(5, 0), []string{"one"}))
	_, err := Load(two, "shop-a")
	require.ErrorIs(t, err, fs.ErrNotExist)
	require.Zero(t, LogStart(two, "shop-a", []string{"one"}, time.Unix(9, 0)))

	other := filepath.Join(t.TempDir(), "other")
	link(t, one, other)
	_, err = Load(other, "shop-a")
	require.NoError(t, err, "the same checkout by another path")
}

func TestLoad_SaysWhenNothingCanBeKept(t *testing.T) {
	root := project(t)
	at := filepath.Join(os.Getenv("HOME"), ".antifailure")
	require.NoError(t, os.WriteFile(at, nil, 0o600))
	require.ErrorIs(t, Save(root, record("shop-a")), ErrNotKept)
	_, err := Load(root, "shop-a")
	require.ErrorIs(t, err, ErrNotKept)
	require.NotErrorIs(t, err, fs.ErrNotExist, "not the same as a branch that was never checked")
	require.NotErrorIs(t, notKept(fs.ErrNotExist), fs.ErrNotExist, "which is what Windows answers here")
}

// An old answer in a directory that cannot be written any more may not be the last.
func TestLoad_DoesNotTrustARecordItCouldNotHaveReplaced(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("a mode does not stop this user from writing")
	}
	root := project(t)
	require.NoError(t, Save(root, record("shop-a")))
	dir := dirOf(t, root)
	require.NoError(t, os.Chmod(dir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	require.ErrorIs(t, Save(root, record("shop-a")), ErrNotKept)
	_, err := Load(root, "shop-a")
	require.ErrorIs(t, err, ErrNotKept)
}

// When the new result cannot take its place, the old one is no longer the last.
func TestSave_TakesTheOldResultAwayWhenItCannotReplaceIt(t *testing.T) {
	root := project(t)
	require.NoError(t, Save(root, record("shop-a")))
	tmp := filepath.Join(dirOf(t, root), fmt.Sprintf("last-run-shop-a.json.%d", os.Getpid()))
	require.NoError(t, os.MkdirAll(filepath.Join(tmp, "in-the-way"), 0o750))
	require.ErrorIs(t, Save(root, record("shop-a")), ErrNotKept)
	_, err := Load(root, "shop-a")
	require.ErrorIs(t, err, fs.ErrNotExist)
}

func TestLogStart_IsNotBelieved(t *testing.T) {
	root := project(t)
	from := time.Unix(100, 0).UTC()
	ids := []string{"web", "worker"}
	require.Zero(t, LogStart(root, "shop-a", ids, from), "nothing kept")
	require.NoError(t, SaveLogStart(root, "shop-a", from, ids))
	require.Equal(t, from, LogStart(root, "shop-a", []string{"worker", "web"}, from), "in any order")
	require.Equal(t, from, LogStart(root, "shop-a", ids, from.Add(time.Hour)))
	require.Zero(t, LogStart(root, "shop-a", ids, from.Add(-time.Second)), "later than the containers")
	require.Zero(t, LogStart(root, "shop-a", ids, time.Time{}), "nobody knows when they were made")
	require.Zero(t, LogStart(root, "shop-a", []string{"web", "other"}, from), "another container")
	require.Zero(t, LogStart(root, "shop-a", []string{"web"}, from), "fewer of them")
	require.NoError(t, SaveLogStart(root, "shop-a", from, nil))
	require.Zero(t, LogStart(root, "shop-a", nil, from), "nobody knows which run")
	require.NoError(t, os.WriteFile(filepath.Join(dirOf(t, root), "log-start-shop-a.json"), []byte("{"), 0o600))
	require.Zero(t, LogStart(root, "shop-a", ids, from), "damaged")
}

// af status and an agent read the record, and it says as much as the run did about
// what is new and what it was compared with.
func TestLoad_KeepsWhatAProblemIsComparedBy(t *testing.T) {
	root := project(t)
	want := record("shop-a")
	want.Run.Since = map[string]string{"workflow|pay": "New: `main` does not have it."}
	want.Run.Load = &report.Load{Routes: []report.LoadRoute{{Route: "GET /", Sent: 5, Compared: true}, {Route: "GET /new", Sent: 5}}}
	want.Run.Verification = &report.Verification{Open: []string{"public.users.email"}, Unread: []string{"public.users.phone"}}
	want.Run.Cleanup = &report.Cleanup{Pending: []string{"container x"}, Kinds: []string{"container"}}
	require.NoError(t, Save(root, want))
	got, err := Load(root, "shop-a")
	require.NoError(t, err)
	require.Equal(t, want.Run.Since, got.Run.Since)
	require.Equal(t, want.Run.Load, got.Run.Load)
	require.Equal(t, want.Run.Verification, got.Run.Verification)
	require.Equal(t, want.Run.Cleanup, got.Run.Cleanup)
}

// A mark the report leaves out of its JSON has to be carried beside it, as
// FromPage is. This finds the next one.
func TestRecord_CarriesEveryFieldTheReportHidesFromJSON(t *testing.T) {
	seen := map[reflect.Type]bool{}
	var walk func(reflect.Type, string)
	walk = func(typ reflect.Type, at string) {
		switch typ.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
			walk(typ.Elem(), at)
		case reflect.Struct:
			if seen[typ] {
				return
			}
			seen[typ] = true
			for i := range typ.NumField() {
				f := typ.Field(i)
				name := typ.Name() + "." + f.Name
				if f.Tag.Get("json") == "-" && name != "Finding.FromPage" && name != "Check.JourneyFailure" {
					t.Errorf("%s (%s) is lost when a record is read back", name, at)
				}
				walk(f.Type, at+"."+f.Name)
			}
		}
	}
	walk(reflect.TypeFor[report.Run](), "Run")
}

func TestCurrent_IsAboutTheCodeThatWasChecked(t *testing.T) {
	root := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	git := func(args ...string) {
		out, err := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@example.test"}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	write := func(body string) {
		require.NoError(t, os.WriteFile(filepath.Join(root, "a.go"), []byte(body), 0o600))
	}
	write("one")
	git("init", "-q")
	git("add", "-A")
	git("commit", "-qm", "one")
	code, err := change.Fingerprint(context.Background(), root)
	require.NoError(t, err)
	r := record("shop-a")
	require.False(t, r.Current(context.Background(), root), "a record with no code is about nothing known")
	r.Code = code
	require.NoError(t, Save(root, r))
	require.True(t, r.Current(context.Background(), root), "writing the record does not make it old")
	write("two")
	require.False(t, r.Current(context.Background(), root))
	write("one")
	require.True(t, r.Current(context.Background(), root))
}

func TestRestoredReportKeepsFailuresAndDistinctEvidence(t *testing.T) {
	root := project(t)
	makeRecord := func(env string) Record {
		r := record(env)
		r.Up = false
		r.Run.Checks = []report.Check{{Name: "orders", Verdict: report.VerdictFail, ExitCode: 7, JourneyFailure: "first failed path: inspect-write"}}
		r.Run.Decisions = []report.Decision{{Action: "inspect", Why: "missing write"}}
		return r
	}
	first := makeRecord("first")
	require.NoError(t, SaveRestored(root, "save", first))
	path := filepath.Join(dirOf(t, root), "last-run-first.json")
	before, err := os.ReadFile(path)
	require.NoError(t, err)
	again := makeRecord("again")
	again.Finished = again.Finished.Add(time.Hour)
	again.Run.Checks[0].DurationMs = 123
	require.NoError(t, SaveRestored(root, "save", again))
	require.EqualValues(t, 123, again.Run.Checks[0].DurationMs)
	_, err = Load(root, "again")
	require.ErrorIs(t, err, fs.ErrNotExist)

	replay := makeRecord("replay")
	require.NoError(t, SaveRestored(root, "replay", replay))
	_, err = Load(root, "replay")
	require.NoError(t, err)
	for _, tc := range []struct {
		name   string
		change func(*Record)
	}{
		{"code", func(r *Record) { r.Code = "other" }},
		{"decision", func(r *Record) { r.Run.Decisions[0].Why = "duplicate write" }},
		{"failure", func(r *Record) { r.Run.Checks[0].ExitCode++ }},
		{"journey", func(r *Record) { r.Run.Checks[0].JourneyFailure = "first failed path: reload" }},
		{"classification", func(r *Record) { r.Run.Findings[1].FromPage = false }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, SaveRestored(root, "save", makeRecord("base-"+tc.name)))
			changed := makeRecord(tc.name)
			tc.change(&changed)
			require.NoError(t, SaveRestored(root, "save", changed))
			_, err := Load(root, tc.name)
			require.NoError(t, err)
		})
	}
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, before, after)
	saved, err := Load(root, "first")
	require.NoError(t, err)
	require.EqualValues(t, 7, saved.Run.Checks[0].ExitCode)
	require.Equal(t, first.Run.Checks[0].JourneyFailure, saved.Run.Checks[0].JourneyFailure)
	require.True(t, saved.Run.Findings[1].FromPage)
}

func TestRestoredReportMissingRecordIsNotAHit(t *testing.T) {
	root := project(t)
	require.NoError(t, SaveRestored(root, "save", record("gone")))
	require.NoError(t, os.Remove(filepath.Join(dirOf(t, root), "last-run-gone.json")))
	require.NoError(t, SaveRestored(root, "save", record("new")))
	_, err := Load(root, "new")
	require.NoError(t, err)
}
