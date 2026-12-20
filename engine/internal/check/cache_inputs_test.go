package check

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// skipOnWindows skips a test that needs symbolic links or a POSIX shell.
func skipOnWindows(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("these tests need symbolic links and /bin/sh")
	}
}

// shSpec is a host check that runs script under /bin/sh, so a test can change
// files while the check is running. It passes when the script exits 0.
func shSpec(name, script string, inputs ...string) Spec {
	return Spec{
		Name:       name,
		Command:    "/bin/sh",
		Args:       []string{"-c", script},
		Timeout:    time.Minute,
		ExpectExit: 0,
		Inputs:     inputs,
	}
}

// countedScript is a script that records one line each time it runs, so
// executions can count the runs.
func countedScript(counter string) string {
	return fmt.Sprintf("echo run >> '%s'", counter)
}

// repointLink replaces the symbolic link at link so it points at target.
func repointLink(t *testing.T, link, target string) {
	t.Helper()
	require.NoError(t, os.Remove(link))
	require.NoError(t, os.Symlink(target, link))
}

// storedEntries is the files in the cache directory, one per recorded pass.
func storedEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := filepath.Glob(filepath.Join(dir, "*.json"))
	require.NoError(t, err)
	return entries
}

// Repointing an unchanged input link to other content must not be answered from
// the record of the old target. The first run stores its pass, a run with nothing
// changed is a hit, and repointing the link makes the next run execute.
func TestCacheInputs_RepointedSymlinkRunsAgain(t *testing.T) {
	skipOnWindows(t)
	root := t.TempDir()
	writeTree(t, root, map[string]string{"store/a.txt": "alpha\n", "store/b.txt": "bravo\n"})
	link := filepath.Join(root, "data", "link.txt")
	require.NoError(t, os.MkdirAll(filepath.Dir(link), 0o755))
	require.NoError(t, os.Symlink("../store/a.txt", link))
	counter := filepath.Join(t.TempDir(), "runs")
	// The link is the only input, so the key rests on the link and nothing else.
	spec := shSpec("unit", countedScript(counter), "data/link.txt")
	r, _ := cacheRunner(t, root)

	first := one(t, r, spec)
	require.Equal(t, VerdictPass, first.Verdict, first.Detail)
	require.False(t, first.Cached)
	require.Equal(t, 1, executions(t, counter))

	hit := one(t, r, spec)
	require.True(t, hit.Cached, "the unchanged link is a hit, so the first pass was stored")
	require.Equal(t, 1, executions(t, counter))

	repointLink(t, link, "../store/b.txt")
	repointed := one(t, r, spec)
	require.False(t, repointed.Cached, "a link repointed to other content must not be answered from the old pass")
	require.Equal(t, 2, executions(t, counter), "the command must run again after the repoint")
}

// The content a link resolves to is part of its key. Editing that file, with the
// link unchanged, makes the next run execute.
func TestCacheInputs_ContentBehindAnUnchangedLinkChangesTheKey(t *testing.T) {
	skipOnWindows(t)
	root := t.TempDir()
	writeTree(t, root, map[string]string{"store/a.txt": "alpha\n"})
	require.NoError(t, os.MkdirAll(filepath.Join(root, "data"), 0o755))
	require.NoError(t, os.Symlink("../store/a.txt", filepath.Join(root, "data", "link.txt")))
	counter := filepath.Join(t.TempDir(), "runs")
	// Only the link is an input. The file it names is outside the glob, so
	// any change to that file has to reach the key through the link.
	spec := shSpec("unit", countedScript(counter), "data/link.txt")
	r, _ := cacheRunner(t, root)

	one(t, r, spec)
	hit := one(t, r, spec)
	require.True(t, hit.Cached)
	require.Equal(t, 1, executions(t, counter))

	writeTree(t, root, map[string]string{"store/a.txt": "alpha, edited\n"})
	edited := one(t, r, spec)
	require.False(t, edited.Cached, "the file behind the unchanged link changed, so the key changed")
	require.Equal(t, 2, executions(t, counter))
}

// A link that resolves to a file outside the repository blocks the check before
// anything runs. Nothing is stored.
func TestCacheInputs_LinkResolvingOutsideRootIsBlockedAndNeverRuns(t *testing.T) {
	skipOnWindows(t)
	root := t.TempDir()
	writeTree(t, root, map[string]string{"data/a.txt": "alpha\n"})
	outside := t.TempDir()
	writeTree(t, outside, map[string]string{"secret.txt": "outside\n"})
	require.NoError(t, os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "data", "link.txt")))
	counter := filepath.Join(t.TempDir(), "runs")
	spec := shSpec("unit", countedScript(counter), "data/*.txt")
	r, _ := cacheRunner(t, root)

	res := one(t, r, spec)
	require.Equal(t, VerdictBlocked, res.Verdict)
	require.Contains(t, res.Detail, "resolves outside the repository")
	require.Equal(t, 0, executions(t, counter), "a blocked check must not run")
	require.Empty(t, storedEntries(t, r.CacheDir), "nothing is stored for a blocked check")
}

// A dangling link and a link to a directory are both blocked before anything
// runs, and neither leaves a record behind.
func TestCacheInputs_DanglingAndDirectoryLinksAreBlockedNeverCached(t *testing.T) {
	skipOnWindows(t)
	cases := map[string]struct {
		target string
		setup  func(t *testing.T, root string)
		reason string
	}{
		"dangling link": {
			target: "missing.txt",
			setup:  func(t *testing.T, root string) {},
			reason: "is dangling",
		},
		"link to a directory": {
			target: "../pkg",
			setup: func(t *testing.T, root string) {
				writeTree(t, root, map[string]string{"pkg/inner.txt": "inner\n"})
			},
			reason: "is a link to a directory",
		},
	}
	for label, c := range cases {
		t.Run(label, func(t *testing.T) {
			root := t.TempDir()
			writeTree(t, root, map[string]string{"data/a.txt": "alpha\n"})
			c.setup(t, root)
			require.NoError(t, os.Symlink(c.target, filepath.Join(root, "data", "link.txt")))
			counter := filepath.Join(t.TempDir(), "runs")
			spec := shSpec("unit", countedScript(counter), "data/*.txt")
			r, _ := cacheRunner(t, root)

			res := one(t, r, spec)
			require.Equal(t, VerdictBlocked, res.Verdict)
			require.Contains(t, res.Detail, c.reason)
			require.Equal(t, 0, executions(t, counter), "a blocked check must not run")
			require.NoFileExists(t, entryPath(r.CacheDir, spec.Name), "a blocked check leaves no record")
		})
	}
}

// An input that cannot be resolved never gets a pass stored, whatever the reason:
// a glob that matched nothing, a dangling link, or a link out of the repository.
// Each case is blocked, runs nothing and leaves no record for the check.
func TestCacheInputs_UnresolvableInputNeverLeavesAPassBehind(t *testing.T) {
	skipOnWindows(t)
	setups := map[string]func(t *testing.T, root string) []string{
		"glob matches nothing": func(t *testing.T, root string) []string {
			return []string{"data/*.rs"}
		},
		"dangling link": func(t *testing.T, root string) []string {
			require.NoError(t, os.Symlink("missing.txt", filepath.Join(root, "data", "link.txt")))
			return []string{"data/*.txt"}
		},
		"link out of the repository": func(t *testing.T, root string) []string {
			outside := t.TempDir()
			writeTree(t, outside, map[string]string{"x.txt": "x\n"})
			require.NoError(t, os.Symlink(filepath.Join(outside, "x.txt"), filepath.Join(root, "data", "link.txt")))
			return []string{"data/*.txt"}
		},
	}
	for label, setup := range setups {
		t.Run(label, func(t *testing.T) {
			root := t.TempDir()
			writeTree(t, root, map[string]string{"data/a.txt": "alpha\n"})
			inputs := setup(t, root)
			counter := filepath.Join(t.TempDir(), "runs")
			spec := shSpec("unit", countedScript(counter), inputs...)
			r, _ := cacheRunner(t, root)

			res := one(t, r, spec)
			require.Equal(t, VerdictBlocked, res.Verdict, res.Detail)
			require.Equal(t, 0, executions(t, counter))
			require.Empty(t, storedEntries(t, r.CacheDir))
		})
	}
}

// A command that changes an input while it runs must not have its pass stored
// under the key of the old content. The result is a pass, shown without the
// cached mark and with the note. Nothing was stored, so the next identical run
// executes again.
func TestCacheInputs_InputChangedDuringRunIsNotStored(t *testing.T) {
	skipOnWindows(t)
	root := t.TempDir()
	writeTree(t, root, map[string]string{"data/a.txt": "alpha\n"})
	counter := filepath.Join(t.TempDir(), "runs")
	input := filepath.Join(root, "data", "a.txt")
	script := fmt.Sprintf("echo run >> '%s'; echo changed > '%s'", counter, input)
	spec := shSpec("unit", script, "data/*.txt")
	r, _ := cacheRunner(t, root)

	first := one(t, r, spec)
	require.Equal(t, VerdictPass, first.Verdict, first.Detail)
	require.False(t, first.Cached)
	require.Equal(t, inputChangedNote, first.CacheNote)
	require.Equal(t, 1, executions(t, counter))
	require.Empty(t, storedEntries(t, r.CacheDir), "the pass must not be stored under the old key")

	second := one(t, r, spec)
	require.False(t, second.Cached, "nothing was stored, so the identical run executes")
	require.Equal(t, 2, executions(t, counter))
}

// A symbolic link repointed while the check runs, to another file in the
// repository, changes the key the run ends with. Nothing is stored, and the note
// says why.
func TestCacheInputs_SymlinkSwappedInsideRootDuringRunIsNotStored(t *testing.T) {
	skipOnWindows(t)
	root := t.TempDir()
	writeTree(t, root, map[string]string{"data/a.txt": "alpha\n", "data/b.txt": "bravo\n"})
	link := filepath.Join(root, "data", "link.txt")
	require.NoError(t, os.Symlink("a.txt", link))
	counter := filepath.Join(t.TempDir(), "runs")
	script := fmt.Sprintf("echo run >> '%s'; rm -f '%s' && ln -s b.txt '%s'", counter, link, link)
	spec := shSpec("unit", script, "data/*.txt")
	r, _ := cacheRunner(t, root)

	first := one(t, r, spec)
	require.Equal(t, VerdictPass, first.Verdict, first.Detail)
	require.False(t, first.Cached)
	require.Equal(t, inputChangedNote, first.CacheNote)
	require.Empty(t, storedEntries(t, r.CacheDir))

	second := one(t, r, spec)
	require.False(t, second.Cached)
	require.Equal(t, 2, executions(t, counter))
}

// A symbolic link swapped to a path outside the repository during the run makes
// the second key fail, so the pass is not stored and the note is set.
func TestCacheInputs_SymlinkSwappedOutsideRootDuringRunIsNotStored(t *testing.T) {
	skipOnWindows(t)
	root := t.TempDir()
	writeTree(t, root, map[string]string{"data/a.txt": "alpha\n"})
	outside := t.TempDir()
	writeTree(t, outside, map[string]string{"x.txt": "outside\n"})
	link := filepath.Join(root, "data", "link.txt")
	require.NoError(t, os.Symlink("a.txt", link))
	counter := filepath.Join(t.TempDir(), "runs")
	script := fmt.Sprintf("echo run >> '%s'; rm -f '%s' && ln -s '%s' '%s'",
		counter, link, filepath.Join(outside, "x.txt"), link)
	spec := shSpec("unit", script, "data/*.txt")
	r, _ := cacheRunner(t, root)

	first := one(t, r, spec)
	require.Equal(t, VerdictPass, first.Verdict, first.Detail)
	require.False(t, first.Cached)
	require.Equal(t, inputChangedNote, first.CacheNote)
	require.Empty(t, storedEntries(t, r.CacheDir))
}

// flipService is a service executor whose image digest is first on the first
// call, later on every call after it, and an error on every call after it when
// laterErr is set. Every command passes.
type flipService struct {
	first, later string
	laterErr     error
	calls, execs int
}

func (f *flipService) Exec(_ context.Context, _ string, _ []string, _ string, _ time.Duration) (ExecResult, error) {
	f.execs++
	return ExecResult{ExitCode: 0, ImageDigest: f.later}, nil
}

func (f *flipService) ImageDigest(_ context.Context, _ string) (string, error) {
	f.calls++
	if f.calls == 1 {
		return f.first, nil
	}
	if f.laterErr != nil {
		return "", f.laterErr
	}
	return f.later, nil
}

// A service check whose image digest changes during the run is keyed twice with
// different digests. The pass is not stored, and the note says so.
func TestCacheInputs_ServiceDigestChangedDuringRunIsNotStored(t *testing.T) {
	root, _, _ := cacheRepo(t)
	svc := &flipService{first: "sha256:aaa", later: "sha256:bbb"}
	r, _ := cacheRunner(t, root)
	r.Service = svc
	spec := Spec{Name: "svc", Command: "npm", Args: []string{"test"}, Service: "api", Timeout: time.Minute, Inputs: []string{"src/**/*.go"}}

	first := one(t, r, spec)
	require.Equal(t, VerdictPass, first.Verdict, first.Detail)
	require.False(t, first.Cached)
	require.Equal(t, inputChangedNote, first.CacheNote)
	require.Empty(t, storedEntries(t, r.CacheDir))

	second := one(t, r, spec)
	require.False(t, second.Cached, "nothing was stored, so the next run executes")
	require.Equal(t, 2, svc.execs)
}

// A service check whose digest cannot be read after the run is not stored either.
// The next run cannot compute a complete key, so it runs without the cache.
func TestCacheInputs_ServiceDigestUnreadableAfterRunIsNotStored(t *testing.T) {
	root, _, _ := cacheRepo(t)
	svc := &flipService{first: "sha256:aaa", laterErr: errors.New("container gone")}
	r, _ := cacheRunner(t, root)
	r.Service = svc
	spec := Spec{Name: "svc", Command: "npm", Args: []string{"test"}, Service: "api", Timeout: time.Minute, Inputs: []string{"src/**/*.go"}}

	first := one(t, r, spec)
	require.Equal(t, VerdictPass, first.Verdict, first.Detail)
	require.False(t, first.Cached)
	require.Equal(t, inputChangedNote, first.CacheNote)
	require.Empty(t, storedEntries(t, r.CacheDir))

	second := one(t, r, spec)
	require.False(t, second.Cached)
	require.Equal(t, 2, svc.execs)
	require.Empty(t, storedEntries(t, r.CacheDir))
}

// The happy path still works: inputs that do not change while the check runs are
// stored, and the next identical run is a hit with no note.
func TestCacheInputs_UnchangedInputsStoreAndHit(t *testing.T) {
	skipOnWindows(t)
	root := t.TempDir()
	writeTree(t, root, map[string]string{"data/a.txt": "alpha\n"})
	require.NoError(t, os.Symlink("a.txt", filepath.Join(root, "data", "link.txt")))
	counter := filepath.Join(t.TempDir(), "runs")
	spec := shSpec("unit", countedScript(counter), "data/*.txt")
	r, _ := cacheRunner(t, root)

	first := one(t, r, spec)
	require.Equal(t, VerdictPass, first.Verdict, first.Detail)
	require.False(t, first.Cached)
	require.Empty(t, first.CacheNote)
	require.Len(t, storedEntries(t, r.CacheDir), 1)

	hit := one(t, r, spec)
	require.True(t, hit.Cached)
	require.Empty(t, hit.CacheNote)
	require.Equal(t, 1, executions(t, counter), "the unchanged check is answered from the record")
}
