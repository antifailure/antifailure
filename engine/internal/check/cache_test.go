package check

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
)

// cacheRunner is a Runner over a repository with the cache on and a fake clock, so
// the age of a cached result is exact and the tests do not wait. The user's
// directories are isolated first, so the key and the entries never touch the real
// home directory.
func cacheRunner(t *testing.T, root string) (*Runner, *clock.Fake) {
	t.Helper()
	isolateHome(t)
	return cacheRunnerIn(t, root)
}

// cacheRunnerIn is cacheRunner without isolating the home directory. A test that
// builds two repositories for one user uses it after one isolateHome call, so both
// share the same key.
func cacheRunnerIn(t *testing.T, root string) (*Runner, *clock.Fake) {
	t.Helper()
	dir, repoID, key, err := CacheLocation(root)
	require.NoError(t, err)
	fake := clock.NewFake(time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC))
	return &Runner{
		Root:      root,
		Clock:     fake,
		Env:       helperEnv,
		CacheDir:  dir,
		CacheKey:  key,
		RepoID:    repoID,
		ReadCache: true,
	}, fake
}

// cacheRepo is a repository with one input file, and a counted check: every
// execution appends its name to counter, so a test can see how many times the
// command really ran.
func cacheRepo(t *testing.T) (root, counter string, spec Spec) {
	t.Helper()
	root = t.TempDir()
	writeTree(t, root, map[string]string{"src/a.go": "package src\n"})
	counter = filepath.Join(t.TempDir(), "runs")
	spec = helperSpec("unit", 0, "record", counter, "unit")
	spec.Inputs = []string{"src/**/*.go"}
	return root, counter, spec
}

// executions is how many times the counted check actually ran.
func executions(t *testing.T, counter string) int {
	t.Helper()
	data, err := os.ReadFile(counter)
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	require.NoError(t, err)
	return len(strings.Fields(string(data)))
}

// The first run executes and records a pass. The second run, with the same
// inputs, is answered from the record: the command does not run, the result says
// it is cached, and it says when the recorded pass ran.
func TestCache_FirstRunExecutesAndTheSecondIsAHit(t *testing.T) {
	root, counter, spec := cacheRepo(t)
	r, clk := cacheRunner(t, root)
	recordedAt := clk.Now()

	first := one(t, r, spec)
	require.Equal(t, VerdictPass, first.Verdict, first.Detail)
	require.False(t, first.Cached)
	require.Equal(t, 1, executions(t, counter))

	clk.Advance(3 * time.Hour)
	second := one(t, r, spec)
	require.Equal(t, VerdictPass, second.Verdict)
	require.True(t, second.Cached, "an unchanged check is answered from the record")
	require.Equal(t, 1, executions(t, counter), "the command must not run again")
	require.Equal(t, time.Duration(0), second.Duration, "nothing ran, so nothing took time")
	require.True(t, recordedAt.Equal(second.CachedAt), "CachedAt is when the recorded pass ran, got %s", second.CachedAt)
	require.Equal(t, spec.ExpectExit, second.ExitCode)
}

// A changed input is a different key, so the check runs and the new pass replaces
// the old record. The run after that, unchanged, is a hit on the new record.
func TestCache_AChangedInputRunsAgain(t *testing.T) {
	root, counter, spec := cacheRepo(t)
	r, _ := cacheRunner(t, root)
	one(t, r, spec)

	writeTree(t, root, map[string]string{"src/a.go": "package src\n\nvar changed = true\n"})
	changed := one(t, r, spec)
	require.False(t, changed.Cached, "a changed input must not be answered from the record")
	require.Equal(t, 2, executions(t, counter))

	again := one(t, r, spec)
	require.True(t, again.Cached)
	require.Equal(t, 2, executions(t, counter))
}

// A failure removes the record. The failing run uses --no-cache so it executes
// with the same key as the recorded pass. The next run, with that same key and
// the failure gone, must execute, because the record was deleted: answering it
// from the older pass would hide the failure that was just observed.
func TestCache_AFailureDeletesTheRecordSoTheNextIdenticalKeyRuns(t *testing.T) {
	root, counter, _ := cacheRepo(t)
	flag := filepath.Join(t.TempDir(), "fail")
	spec := helperSpec("unit", 0, "flagged", flag, counter, "unit")
	spec.Inputs = []string{"src/**/*.go"}
	r, _ := cacheRunner(t, root)

	pass := one(t, r, spec)
	require.Equal(t, VerdictPass, pass.Verdict, pass.Detail)
	require.Equal(t, 1, executions(t, counter))

	require.NoError(t, os.WriteFile(flag, nil, 0o644))
	r.NoCache = true
	failed := one(t, r, spec)
	require.Equal(t, VerdictFail, failed.Verdict)
	require.Equal(t, 2, executions(t, counter))

	require.NoError(t, os.Remove(flag))
	r.NoCache = false
	next := one(t, r, spec)
	require.False(t, next.Cached, "the record was deleted by the failure, so the identical key must run")
	require.Equal(t, VerdictPass, next.Verdict)
	require.Equal(t, 3, executions(t, counter))
}

// --no-cache runs a check whose key matches the record. It still records the
// fresh pass, so a later run without the flag is answered from that run.
func TestCache_NoCacheRunsOnAnIdenticalKeyAndStillRecords(t *testing.T) {
	root, counter, spec := cacheRepo(t)
	r, _ := cacheRunner(t, root)
	one(t, r, spec)
	require.Equal(t, 1, executions(t, counter))

	r.NoCache = true
	forced := one(t, r, spec)
	require.False(t, forced.Cached)
	require.Equal(t, 2, executions(t, counter), "--no-cache forces the command to run")

	r.NoCache = false
	after := one(t, r, spec)
	require.True(t, after.Cached, "the forced pass was recorded, so the next run is a hit")
	require.Equal(t, 2, executions(t, counter))
}

// A glob that matches nothing blocks the check. The command is not run, and no
// record is written. --no-cache does not change that, because the problem is the
// inputs, not the cache.
func TestCache_AnEmptyGlobBlocksAndNothingRunsOrIsStored(t *testing.T) {
	root, counter, spec := cacheRepo(t)
	spec.Inputs = []string{"src/**/*.rs"}
	r, _ := cacheRunner(t, root)

	for _, noCache := range []bool{false, true} {
		r.NoCache = noCache
		res := one(t, r, spec)
		require.Equal(t, VerdictBlocked, res.Verdict)
		require.Equal(t, `inputs pattern "src/**/*.rs" matched no files, so there is nothing to key the cache on; fix the pattern or remove inputs`, res.Detail)
	}
	require.Equal(t, 0, executions(t, counter), "a blocked check must not run")
	entries, _ := filepath.Glob(filepath.Join(r.CacheDir, "*.json"))
	require.Empty(t, entries, "nothing is stored for a blocked check")
}

// A corrupt, unreadable, wrong-version or wrong-name record is a miss, never an
// error. The check runs, and the next success overwrites the record with a valid
// one.
func TestCache_DamagedRecordIsAMissAndIsRewritten(t *testing.T) {
	root, counter, spec := cacheRepo(t)
	r, _ := cacheRunner(t, root)
	one(t, r, spec)
	path := entryPath(r.CacheDir, spec.Name)

	damaged := map[string]string{
		"corrupt JSON":  "{not json",
		"wrong version": `{"v":2,"name":"unit","key":"x","sha":"","at":"2026-12-11T09:00:00Z","durationMs":0}`,
		"wrong name":    `{"v":1,"name":"someone-else","key":"x","sha":"","at":"2026-12-11T09:00:00Z","durationMs":0}`,
		"empty file":    "",
	}
	runs := executions(t, counter)
	for label, body := range damaged {
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
		res := one(t, r, spec)
		require.Equal(t, VerdictPass, res.Verdict, "%s: %s", label, res.Detail)
		require.False(t, res.Cached, "%s must be a miss", label)
		runs++
		require.Equal(t, runs, executions(t, counter), "%s: the check must run", label)
		_, status := readEntry(r.CacheDir, spec.Name, r.RepoID, r.CacheKey)
		require.Equal(t, entryHit, status, "%s: the next success must leave a valid record", label)
	}
}

// A check with no inputs is never cached: nothing says what it depends on, so
// it runs every time and no record is written for it.
func TestCache_ChecksWithNoInputsAlwaysRun(t *testing.T) {
	root, counter, spec := cacheRepo(t)
	spec.Inputs = nil
	r, _ := cacheRunner(t, root)
	one(t, r, spec)
	again := one(t, r, spec)
	require.False(t, again.Cached)
	require.Equal(t, 2, executions(t, counter))
	entries, _ := filepath.Glob(filepath.Join(r.CacheDir, "*.json"))
	require.Empty(t, entries)
}

// With no cache directory there is no cache, so a check with inputs runs every
// time, exactly as it did before the cache existed.
func TestCache_NoCacheDirectoryMeansNoCache(t *testing.T) {
	root, counter, spec := cacheRepo(t)
	r, _ := cacheRunner(t, root)
	r.CacheDir = ""
	one(t, r, spec)
	one(t, r, spec)
	require.Equal(t, 2, executions(t, counter))
}

// Two checks with the same inputs and command but different names keep separate
// records. A pass for one never answers the other.
func TestCache_RecordsAreKeyedByCheckName(t *testing.T) {
	root, counter, unit := cacheRepo(t)
	lint := unit
	lint.Name = "lint"
	r, _ := cacheRunner(t, root)

	one(t, r, unit)
	res := one(t, r, lint)
	require.False(t, res.Cached, "a different check name is a different record")
	require.Equal(t, 2, executions(t, counter))
}

// A service check's image digest is part of its key. The same digest is a hit;
// a new digest is a miss, because the toolchain it would run in has changed.
func TestCache_ServiceDigestChangeIsAMiss(t *testing.T) {
	root, _, _ := cacheRepo(t)
	svc := &cacheService{digest: "sha256:aaa"}
	r, _ := cacheRunner(t, root)
	r.Service = svc
	spec := Spec{Name: "svc", Command: "npm", Args: []string{"test"}, Service: "api", Timeout: time.Minute, Inputs: []string{"src/**/*.go"}}

	first := one(t, r, spec)
	require.Equal(t, VerdictPass, first.Verdict, first.Detail)
	require.Equal(t, 1, svc.calls)

	again := one(t, r, spec)
	require.True(t, again.Cached)
	require.Equal(t, 1, svc.calls, "the same digest is answered from the record")
	require.Equal(t, "sha256:aaa", again.ImageDigest, "the digest a hit was keyed on is reported")

	svc.digest = "sha256:bbb"
	changed := one(t, r, spec)
	require.False(t, changed.Cached, "a new image digest is a miss")
	require.Equal(t, 2, svc.calls)
	require.Equal(t, "sha256:bbb", changed.ImageDigest)
}

// When the digest cannot be read the check runs without the cache, so nothing is
// recorded against a key that was not complete.
func TestCache_UnreadableServiceDigestRunsWithoutTheCache(t *testing.T) {
	root, _, _ := cacheRepo(t)
	svc := &cacheService{digestErr: errors.New("no such container")}
	r, _ := cacheRunner(t, root)
	r.Service = svc
	spec := Spec{Name: "svc", Command: "npm", Service: "api", Timeout: time.Minute, Inputs: []string{"src/**/*.go"}}

	one(t, r, spec)
	again := one(t, r, spec)
	require.False(t, again.Cached)
	require.Equal(t, 2, svc.calls)
	entries, _ := filepath.Glob(filepath.Join(r.CacheDir, "*.json"))
	require.Empty(t, entries)
}

// A check whose inputs have a symlink pointing outside the repository is blocked
// before it runs.
func TestCache_SymlinkOutsideTheRootBlocksWithoutRunning(t *testing.T) {
	root, counter, spec := cacheRepo(t)
	outside := t.TempDir()
	writeTree(t, outside, map[string]string{"x.go": "package x\n"})
	require.NoError(t, os.Symlink(filepath.Join(outside, "x.go"), filepath.Join(root, "src", "escape.go")))
	r, _ := cacheRunner(t, root)

	res := one(t, r, spec)
	require.Equal(t, VerdictBlocked, res.Verdict)
	require.Contains(t, res.Detail, "resolves outside the repository")
	require.Equal(t, 0, executions(t, counter))
}

// The commit a pass ran at is recorded and reported with the cached result. A
// repository that is not under git records no commit, and the result is still a
// valid cache hit.
func TestCache_RecordsTheCommitThePassRanOn(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root, _, spec := cacheRepo(t)
	gitRun(t, root, "init", "-q")
	gitRun(t, root, "add", "-A")
	gitRun(t, root, "-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "-q", "-m", "one")
	head := strings.TrimSpace(gitRun(t, root, "rev-parse", "HEAD"))

	r, _ := cacheRunner(t, root)
	one(t, r, spec)
	hit := one(t, r, spec)
	require.True(t, hit.Cached)
	require.Equal(t, head, hit.CachedSHA)
}

func TestCache_NotAGitRepositoryRecordsNoCommit(t *testing.T) {
	root, _, spec := cacheRepo(t)
	r, _ := cacheRunner(t, root)
	one(t, r, spec)
	hit := one(t, r, spec)
	require.True(t, hit.Cached)
	require.Empty(t, hit.CachedSHA, "no git repository means no commit, and that is not an error")
}

// The record is private: a directory only its owner can enter and a file only its
// owner can read. POSIX permissions only.
func TestCache_RecordIsPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions do not apply on Windows")
	}
	root, _, spec := cacheRepo(t)
	r, _ := cacheRunner(t, root)
	one(t, r, spec)

	dirInfo, err := os.Stat(r.CacheDir)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o700), dirInfo.Mode().Perm())
	fileInfo, err := os.Stat(entryPath(r.CacheDir, spec.Name))
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), fileInfo.Mode().Perm())
}

// Two processes that finish the same check write the same key. Each write is a
// complete file renamed into place, so the record is always one of the two whole
// writes, never a mixture.
func TestCache_LastWriterWinsWithWholeFiles(t *testing.T) {
	dir := t.TempDir()
	macKey := testMACKey()
	first := cacheEntry{V: cacheVersion, Repo: "repo", Name: "unit", Key: "k", SHA: "aaa1111", At: time.Unix(1, 0).UTC()}
	second := cacheEntry{V: cacheVersion, Repo: "repo", Name: "unit", Key: "k", SHA: "bbb2222", At: time.Unix(2, 0).UTC()}
	require.NoError(t, writeEntry(dir, first, macKey))
	require.NoError(t, writeEntry(dir, second, macKey))
	got, status := readEntry(dir, "unit", "repo", macKey)
	require.Equal(t, entryHit, status)
	require.Equal(t, second.SHA, got.SHA, "the later rename is the record that stays")
	require.Equal(t, "k", got.Key)
}

func TestCache_ServiceEvidenceMustBeReadAgain(t *testing.T) {
	root, _, _ := cacheRepo(t)
	svc := &cacheService{digest: "sha256:aaa"}
	r, _ := cacheRunner(t, root)
	r.Service = svc
	spec := Spec{Name: "submission", Service: "shop", Command: "inspect", Inputs: []string{"src/**/*.go"}, Args: []string{"--af-evidence-v1"}}
	for _, tc := range []struct {
		exit int
		want string
	}{{0, VerdictPass}, {2, VerdictBlocked}, {1, VerdictFail}, {0, VerdictPass}} {
		svc.exit = tc.exit
		got := one(t, r, spec)
		require.Equal(t, tc.want, got.Verdict)
		require.False(t, got.Cached)
	}
	require.Equal(t, 4, svc.calls)
}

// cacheService counts executions and reports the configured digest and exit code.
type cacheService struct {
	exit      int
	digest    string
	digestErr error
	calls     int
}

func (c *cacheService) Exec(_ context.Context, _ string, _ []string, _ string, _ time.Duration) (ExecResult, error) {
	c.calls++
	return ExecResult{ExitCode: c.exit, ImageDigest: c.digest}, nil
}

func (c *cacheService) ImageDigest(_ context.Context, _ string) (string, error) {
	if c.digestErr != nil {
		return "", c.digestErr
	}
	return c.digest, nil
}

// gitRun runs git in dir and returns its output, failing the test on error.
func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return string(out)
}

// With reads off (the Runner's zero value, and what CI and pull request runs
// get), an unchanged key still executes: no entry is trusted as a verdict.
func TestCache_ReadsAreOffUnlessAskedFor(t *testing.T) {
	root, counter, spec := cacheRepo(t)
	r, _ := cacheRunner(t, root)
	r.Run(context.Background(), []Spec{spec})
	r.ReadCache = false
	res := r.Run(context.Background(), []Spec{spec})
	if res[0].Cached {
		t.Fatal("an identical key was answered from the cache although reads are off")
	}
	if got := executions(t, counter); got != 2 {
		t.Fatalf("the check ran %d times, want 2", got)
	}
}

func TestPlanFeedbackRequiresFreshEvidence(t *testing.T) {
	root, counter, spec := cacheRepo(t)
	r, _ := cacheRunner(t, root)
	require.Equal(t, VerdictPass, one(t, r, spec).Verdict)
	fail := helperSpec("worker", 1, "record", counter, "worker")
	plan := Plan{Observe: func(result Result) bool { return result.Verdict == VerdictFail }}
	results := r.RunPlanned(t.Context(), []Spec{fail, spec}, plan)
	require.Equal(t, VerdictFail, results[0].Verdict)
	require.Equal(t, VerdictPass, results[1].Verdict)
	require.False(t, results[1].Cached)
	require.True(t, one(t, r, spec).Cached)
}

func TestPlanFreshOnlyRerunsAffectedCommands(t *testing.T) {
	root, counter, spec := cacheRepo(t)
	r, _ := cacheRunner(t, root)
	other := spec
	other.Name = "unrelated"
	specs := []Spec{spec, other}
	r.Run(t.Context(), specs)
	results := r.RunPlanned(t.Context(), specs, Plan{Fresh: map[string]bool{spec.Name: true}})
	require.Equal(t, VerdictPass, results[0].Verdict)
	require.False(t, results[0].Cached)
	require.True(t, results[1].Cached)
	require.Equal(t, 3, executions(t, counter))
}
