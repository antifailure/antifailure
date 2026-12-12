package check

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// testMACKey is the key the tests sign entries with. It is built at run time.
func testMACKey() []byte { return bytes.Repeat([]byte{0x5a}, cacheKeySize) }

// otherMACKey is a key that is not the cache's, for forging an entry.
func otherMACKey() []byte { return bytes.Repeat([]byte{0xa5}, cacheKeySize) }

// readEntryFile is the entry a check wrote, parsed as the struct.
func readEntryFile(t *testing.T, dir, name string) cacheEntry {
	t.Helper()
	data, err := os.ReadFile(entryPath(dir, name))
	require.NoError(t, err)
	var e cacheEntry
	require.NoError(t, json.Unmarshal(data, &e))
	return e
}

// readRawEntry is the entry file as loose JSON, so a test can edit one field and
// leave the rest exactly as it was written.
func readRawEntry(t *testing.T, dir, name string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(entryPath(dir, name))
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(data, &m))
	return m
}

// writeRawEntry writes an entry file from loose JSON, as an attacker or a copy
// would leave it.
func writeRawEntry(t *testing.T, dir, name string, m map[string]any) {
	t.Helper()
	data, err := json.Marshal(m)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(entryPath(dir, name), data, 0o600))
}

// writeEntryFile writes a struct entry as its file, with the MAC it carries.
func writeEntryFile(t *testing.T, dir, name string, e cacheEntry) {
	t.Helper()
	data, err := json.Marshal(e)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(entryPath(dir, name), data, 0o600))
}

// A forged entry is one that a pull request or a copy could write: the right name
// and the right key, but no MAC, or a MAC made with a key that is not the user's.
// Neither may answer for the check. The check runs, and the result says so.
func TestCache_ForgedEntriesAreIgnoredAndTheCheckRuns(t *testing.T) {
	root, counter, spec := cacheRepo(t)
	r, _ := cacheRunner(t, root)
	seeded := one(t, r, spec)
	require.Equal(t, VerdictPass, seeded.Verdict, seeded.Detail)
	genuine := readEntryFile(t, r.CacheDir, spec.Name)
	require.NotEmpty(t, genuine.MAC, "a genuine entry carries a MAC")

	noMAC := genuine
	noMAC.MAC = ""
	otherKeyed := genuine
	otherKeyed.MAC = entryMAC(genuine, otherMACKey())
	forgeries := map[string]cacheEntry{
		"no MAC":               noMAC,
		"MAC from another key": otherKeyed,
	}
	for label, forged := range forgeries {
		require.Equal(t, genuine.Key, forged.Key, "%s: the forgery carries the right key", label)
		writeEntryFile(t, r.CacheDir, spec.Name, forged)

		before := executions(t, counter)
		res := one(t, r, spec)
		require.Equal(t, VerdictPass, res.Verdict, "%s: %s", label, res.Detail)
		require.False(t, res.Cached, "%s: a forged entry must not answer", label)
		require.Equal(t, before+1, executions(t, counter), "%s: the command must run", label)
		require.Equal(t, cacheTamperedNote, res.CacheNote, "%s", label)
	}
}

// An entry that was written genuinely and then edited is tampered. Each field the
// MAC covers is changed in turn, and each edit must stop the entry answering.
func TestCache_EditedEntriesAreIgnoredAndTheCheckRuns(t *testing.T) {
	edits := map[string]map[string]any{
		"sha": {"sha": "0123456789abcdef0123456789abcdef01234567"},
		"at":  {"at": "2001-01-01T00:00:00Z"},
	}
	for label, edit := range edits {
		root, counter, spec := cacheRepo(t)
		r, _ := cacheRunner(t, root)
		one(t, r, spec)

		m := readRawEntry(t, r.CacheDir, spec.Name)
		for k, v := range edit {
			m[k] = v
		}
		writeRawEntry(t, r.CacheDir, spec.Name, m)

		before := executions(t, counter)
		res := one(t, r, spec)
		require.False(t, res.Cached, "%s edited: the edited entry must not answer", label)
		require.Equal(t, before+1, executions(t, counter), "%s edited: the command must run", label)
		require.Equal(t, cacheTamperedNote, res.CacheNote, "%s edited", label)
	}
}

// An entry copied from another repository is ignored. A plain copy fails on its
// repository field. A copy whose repository field has been rewritten to this
// repository's id still fails, because the MAC covers the repository.
func TestCache_AnEntryFromAnotherRepositoryIsIgnored(t *testing.T) {
	isolateHome(t)
	rootA, counter, spec := cacheRepo(t)
	rootB := t.TempDir()
	writeTree(t, rootB, map[string]string{"src/a.go": "package src\n"})
	rA, _ := cacheRunnerIn(t, rootA)
	rB, _ := cacheRunnerIn(t, rootB)
	require.NotEqual(t, rA.RepoID, rB.RepoID)
	require.NotEqual(t, rA.CacheKey, rB.CacheKey, "each repository has its own derived key, so an entry signed for one is not valid for the other")

	one(t, rA, spec)
	genuine := readRawEntry(t, rA.CacheDir, spec.Name)

	writeRawEntry(t, rB.CacheDir, spec.Name, genuine)
	before := executions(t, counter)
	res := one(t, rB, spec)
	require.False(t, res.Cached, "a plain copy from another repository must not answer")
	require.Equal(t, before+1, executions(t, counter))
	require.Equal(t, cacheTamperedNote, res.CacheNote)

	genuine["repo"] = rB.RepoID
	writeRawEntry(t, rB.CacheDir, spec.Name, genuine)
	before = executions(t, counter)
	res = one(t, rB, spec)
	require.False(t, res.Cached, "a copy with the repository field rewritten must still fail the MAC")
	require.Equal(t, before+1, executions(t, counter))
	require.Equal(t, cacheTamperedNote, res.CacheNote)
}

// A genuine entry answers the next identical run, and carries no note: a clean
// cache says nothing about itself.
func TestCache_AGenuineEntryRoundTrips(t *testing.T) {
	root, counter, spec := cacheRepo(t)
	r, _ := cacheRunner(t, root)

	first := one(t, r, spec)
	require.Equal(t, VerdictPass, first.Verdict, first.Detail)
	require.Empty(t, first.CacheNote)

	second := one(t, r, spec)
	require.True(t, second.Cached, "a genuine entry answers the next identical run")
	require.Empty(t, second.CacheNote)
	require.Equal(t, 1, executions(t, counter))
}

// An entry in the old format, at the path the cache used to keep entries in
// inside the repository, is never read. The check runs and the file is left as it
// was.
func TestCache_OldInRepositoryEntriesAreNeverRead(t *testing.T) {
	root, counter, spec := cacheRepo(t)
	r, _ := cacheRunner(t, root)
	one(t, r, spec)
	key := readEntryFile(t, r.CacheDir, spec.Name).Key
	require.NoError(t, os.Remove(entryPath(r.CacheDir, spec.Name)), "only the old in-repository entry may answer")

	legacyDir := filepath.Join(root, ".antifailure", "check-cache")
	require.NoError(t, os.MkdirAll(legacyDir, 0o700))
	legacy := []byte(`{"v":1,"name":"unit","key":"` + key + `","sha":"legacy","at":"2026-12-11T09:00:00Z","durationMs":0}`)
	legacyPath := entryPath(legacyDir, spec.Name)
	require.NoError(t, os.WriteFile(legacyPath, legacy, 0o600))

	before := executions(t, counter)
	res := one(t, r, spec)
	require.False(t, res.Cached, "an old in-repository entry must never answer")
	require.Equal(t, before+1, executions(t, counter), "the check must run")
	require.Empty(t, res.CacheNote, "an entry that is never read is not tampered, it is ignored")

	after, err := os.ReadFile(legacyPath)
	require.NoError(t, err)
	require.Equal(t, legacy, after, "the old entry is left as it was")
}
