package check

import (
	"crypto/hkdf"
	"crypto/sha256"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

// The per-repository key is HKDF-SHA256 over the user's machine key, with an empty
// salt and the repository's id in the info. The test derives it again itself and
// compares, so a change to the derivation is caught here.
func TestCacheLocation_KeyIsDerivedFromTheMachineKeyForThisRepository(t *testing.T) {
	isolateHome(t)
	root := t.TempDir()
	dir, repoID, derived, err := CacheLocation(root)
	require.NoError(t, err)
	require.NotEmpty(t, dir)

	machine, err := os.ReadFile(keyFilePath(t))
	require.NoError(t, err)
	require.Len(t, machine, cacheKeySize)

	want, err := hkdf.Key(sha256.New, machine, nil, "antifailure check cache v2 "+repoID, cacheKeySize)
	require.NoError(t, err)
	require.Equal(t, want, derived, "the key is HKDF-SHA256(machine key, empty salt, info = label + repository id)")
}

// The derived key is not the machine key. An entry signed with the machine key
// directly would be valid for every repository, so the two must differ.
func TestCacheLocation_DerivedKeyDiffersFromTheMachineKey(t *testing.T) {
	isolateHome(t)
	root := t.TempDir()
	_, _, derived, err := CacheLocation(root)
	require.NoError(t, err)

	machine, err := os.ReadFile(keyFilePath(t))
	require.NoError(t, err)
	require.NotEqual(t, machine, derived, "the entries are signed with a derived key, never with the machine key itself")
}

// Two repositories get different derived keys, and each is stable across calls.
func TestCacheLocation_TwoRepositoriesGetDifferentDerivedKeys(t *testing.T) {
	isolateHome(t)
	rootA, rootB := t.TempDir(), t.TempDir()
	_, _, keyA, err := CacheLocation(rootA)
	require.NoError(t, err)
	_, _, keyB, err := CacheLocation(rootB)
	require.NoError(t, err)
	_, _, keyAAgain, err := CacheLocation(rootA)
	require.NoError(t, err)

	require.NotEqual(t, keyA, keyB, "two repositories never share a key")
	require.Equal(t, keyA, keyAAgain)
}

// An entry written for repository A is signed with A's derived key. Copied into B's
// cache directory under B's entry path, it is ignored and reported as tampered, even
// when its repository field is rewritten to B's id. The MAC is what fails, because
// B's key is different.
func TestCache_EntrySignedForRepoAIsTamperedInRepoB(t *testing.T) {
	isolateHome(t)
	rootA, counter, spec := cacheRepo(t)
	rootB := t.TempDir()
	writeTree(t, rootB, map[string]string{"src/a.go": "package src\n"})
	rA, _ := cacheRunnerIn(t, rootA)
	rB, _ := cacheRunnerIn(t, rootB)

	one(t, rA, spec)
	genuine := readEntryFile(t, rA.CacheDir, spec.Name)
	require.Equal(t, entryMAC(genuine, rA.CacheKey), genuine.MAC, "the stored MAC is under A's derived key")
	require.NotEqual(t, entryMAC(genuine, rB.CacheKey), genuine.MAC, "B's derived key does not verify it")

	rewritten := readRawEntry(t, rA.CacheDir, spec.Name)
	rewritten["repo"] = rB.RepoID
	writeRawEntry(t, rB.CacheDir, spec.Name, rewritten)

	before := executions(t, counter)
	res := one(t, rB, spec)
	require.False(t, res.Cached, "an entry signed for another repository must not answer")
	require.Equal(t, before+1, executions(t, counter), "the check runs")
	require.Equal(t, cacheTamperedNote, res.CacheNote, "it is reported as tampered")
}
