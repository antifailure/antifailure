package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const repoRoot = "../.."

func readRepo(t *testing.T, name string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(repoRoot, name))
	require.NoError(t, err)
	return string(body)
}

func TestDefaultContextStaysSmall(t *testing.T) {
	body := readRepo(t, mapFile)
	require.LessOrEqual(t, len(body), 2048, "move task-specific instructions to the linked guide")
	require.Contains(t, body, "("+tasksFile+")")
}

// Everything the map and the task guide name exists.
func TestTheMapIsTrue(t *testing.T) {
	c, err := newChecker(repoRoot)
	require.NoError(t, err)
	for _, file := range []string{mapFile, tasksFile} {
		require.True(t, c.tracked[file], "%s must be in a fresh clone", file)
		problems, checked := c.checkMap(file, readRepo(t, file))
		require.Empty(t, problems, "%s", strings.Join(problems, "\n"))
		require.NotZero(t, checked, "nothing in %s was checked", file)
	}
}

func TestThePackageListIsCurrent(t *testing.T) {
	want, err := packageList(repoRoot)
	require.NoError(t, err)
	require.Equal(t, want, readRepo(t, packagesFile), "run `go run ./tools/repomap` from the repository root")
}

func TestPeopleAreSentToTheMap(t *testing.T) {
	require.Contains(t, readRepo(t, "CONTRIBUTING.md"), "(AGENTS.md)")
}

// TestTheMapIsTrue checks each reference, but cannot tell when one is missing.
func TestEachJobExplainsWhatToChangeAndHowToCheckIt(t *testing.T) {
	body := readRepo(t, tasksFile)
	section, _, _ := strings.Cut(body, "\n## Generated files")
	jobs := strings.Split(section, "\n### ")[1:]
	require.Len(t, jobs, 10, "the contributor guide promises ten jobs")
	for _, job := range jobs {
		title, steps, _ := strings.Cut(job, "\n")
		t.Run(title, func(t *testing.T) {
			require.Regexp(t, `(?m)^\*\*Expected result:\*\* \S`, steps)
			edit, proof, found := strings.Cut(steps, "\n- Prove it")
			require.True(t, found, "show how to check the result")
			require.Regexp(t, "`[a-z]+/[^` ]+`", edit, "name a file or directory to edit")
			command, _, _ := strings.Cut(proof, "\n")
			require.Regexp(t, "`(just |cd |npm |go test |node --test )[^`]+`", command, "give a command to run")
		})
	}
}

// One wrong thing at a time in the real AGENTS.md, so that each rule is seen
// to refuse something.
func TestAWrongClaimIsFound(t *testing.T) {
	c, err := newChecker(repoRoot)
	require.NoError(t, err)
	body := readRepo(t, mapFile)

	for name, tc := range map[string]struct{ add, want string }{
		"a file that is gone":              {"`engine/internal/report/gone.go`", "git tracks no such path"},
		"a pattern that matches nothing":   {"`engine/internal/gone_*.go`", "matches nothing"},
		"a symbol that is gone":            {"`engine/internal/report/policy.go:Gone`", "does not contain Gone"},
		"a link to nothing":                {"[x](engine/GONE.md)", "git tracks no such path"},
		"a recipe that is gone":            {"`just gone`", "no recipe called gone"},
		"a tool that is gone":              {"`go run ./tools/gone`", "git tracks no such path"},
		"a program that is a package":      {"`go run ./tools/internal/shard`", "is not a program"},
		"a tool flag that is gone":         {"`go run ./tools/gendrift -gone .`", "no flag -gone"},
		"a package that is gone":           {"`cd engine && go test ./internal/gone`", "git tracks no such path"},
		"the second package is gone":       {"`cd engine && go test ./internal/report ./internal/gone`", "git tracks no such path"},
		"a directory that is gone":         {"`cd gone && just gate`", "git tracks no such path"},
		"a test that is gone":              {"`cd engine && go test ./internal/report -run TestGone`", "no test matches"},
		"one of two tests is gone":         {"`cd engine && go test ./internal/report -run 'Verdict|Gone'`", "no test matches"},
		"a test flag that is gone":         {"`cd engine && go test ./internal/report -update-gone`", "declares the flag -update-gone"},
		"an npm script that is gone":       {"`npm --prefix console run gone`", "no script called gone"},
		"an npm project that is gone":      {"`npm --prefix gone test`", "git tracks no such path"},
		"a workspace that is gone":         {"`npm --prefix web test --workspace packages/gone`", "git tracks no such path"},
		"a node test that is gone":         {"`cd runner && node --test test/gone.test.ts`", "git tracks no such path"},
		"a variable nothing reads":         {"`AF_GONE_" + "VARIABLE`", "no code reads"},
		"a variable before a command":      {"`AF_GONE_" + "VARIABLE=1 just gate`", "no code reads"},
		"an af command that is gone":       {"`af gone`", "no heading for this command"},
		"a command in a block":             {"\n```\njust gone\n```", "no recipe called gone"},
		"a command it cannot read":         {"`make all`", "no rule here checks"},
		"code it cannot classify":          {"`what?`", "nothing can check it"},
		"a backtick that is never closed":  {"`engine/gone", "not closed"},
		"a code block that is not closed":  {"\n```\njust gate", "code block is not closed"},
		"more lines than the limit allows": {strings.Repeat("\n", mapMaxLines), "the limit is 150"},
	} {
		t.Run(name, func(t *testing.T) {
			problems, _ := c.checkMap(mapFile, body+"\n"+tc.add+"\n")
			require.NotEmpty(t, problems, "this was accepted: %s", tc.add)
			require.Contains(t, strings.Join(problems, "\n"), tc.want)
		})
	}

	t.Run("a first line that names no local notes", func(t *testing.T) {
		_, rest, _ := strings.Cut(body, "\n")
		problems, _ := c.checkMap(mapFile, "A map.\n"+rest)
		require.Len(t, problems, len(localNotes))
	})
}

// A tracked CLAUDE.md or PROGRESS.md at the root would replace the untracked
// one somebody keeps there.
func TestATrackedLocalNoteIsRefused(t *testing.T) {
	for _, note := range localNotes {
		c := &checker{tracked: map[string]bool{note: true}}
		problems, _ := c.checkMap(mapFile, "`CLAUDE.md` `PROGRESS.md`\n")
		require.Len(t, problems, 1)
		require.Contains(t, problems[0], note+" is tracked")
	}
}

// A path counts when git has it. A file that is only on this disk does not.
func TestAnUntrackedFileDoesNotCount(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"kept.go", "dir/kept.go", "loose.go"} {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte("package x\n"), 0o600))
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "kept.go", "dir/kept.go"}} {
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	c, err := newChecker(root)
	require.NoError(t, err)
	require.NoError(t, c.path("kept.go"))
	require.NoError(t, c.path("dir/"))
	require.Error(t, c.path("loose.go"))

	_, err = newChecker(t.TempDir())
	require.Error(t, err, "a directory git knows nothing about must not pass")

	empty := t.TempDir()
	require.NoError(t, exec.Command("git", "-C", empty, "init", "-q").Run())
	_, err = newChecker(empty)
	require.ErrorContains(t, err, "git tracks nothing")
}

func TestPackageList(t *testing.T) {
	write := func(t *testing.T, files map[string]string) string {
		root := t.TempDir()
		for name, body := range files {
			file := filepath.Join(root, "engine", name)
			require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
			require.NoError(t, os.WriteFile(file, []byte(body), 0o600))
		}
		return root
	}

	t.Run("takes the first sentence and skips what is not a package", func(t *testing.T) {
		got, err := packageList(write(t, map[string]string{
			"a/a.go":          "// Package a does one thing. And more.\npackage a\n",
			"a/other.go":      "// This file is about something else.\npackage a\n",
			"a/a_test.go":     "// Package a is described by a test.\npackage a\n",
			"a/testdata/t.go": "package broken\n",
			"cmd/x/main.go":   "// Command x runs.\npackage main\n",
			"only/o_test.go":  "package only\n",
		}))
		require.NoError(t, err)
		require.Equal(t, packagesHeader+"- `engine/a` does one thing.\n- `engine/cmd/x` runs.\n", got)
	})

	for name, tc := range map[string]struct {
		files map[string]string
		want  string
	}{
		"no comment":       {map[string]string{"a/a.go": "package a\n"}, `starts with "Package a"`},
		"another opening":  {map[string]string{"a/a.go": "// Helpers for a.\npackage a\n"}, `starts with "Package a"`},
		"two descriptions": {map[string]string{"a/a.go": "// Package a does x.\npackage a\n", "a/b.go": "// Package a does y.\npackage a\n"}, "keep one"},
		"does not parse":   {map[string]string{"a/a.go": "nonsense\n"}, "engine/a"},
		"no packages":      {map[string]string{"README.md": "x\n"}, "no Go package"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := packageList(write(t, tc.files))
			require.ErrorContains(t, err, tc.want)
		})
	}
}
