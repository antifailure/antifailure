package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/security"
	"github.com/antifailure/antifailure/engine/internal/supply"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func (f *fakeReader) RepoReader(context.Context, env.ChangeOptions) (func(string, bool) (string, bool, error), error) {
	return nil, errors.New("this reader has no repository")
}

// repoReader is a fakeReader with files.
type repoReader struct {
	*fakeReader
	now map[string]string
}

func (r repoReader) RepoReader(context.Context, env.ChangeOptions) (func(string, bool) (string, bool, error), error) {
	return func(p string, base bool) (string, bool, error) {
		body, ok := r.now[p]
		if base {
			return "requests\n", true, nil
		}
		return body, ok, nil
	}, nil
}

func dependencyRun(o changeReader) ([]report.Finding, report.Run) {
	reg := security.NewRegistry()
	reg.Register(supply.New())
	run := report.Run{URL: "http://twin.local"}
	return securityFindings(context.Background(), testEnv(), o, reg, report.Configure(nil), &run, nil, nil, "", "", 0), run
}

// A requirements file goes from the change to a finding, a kind without rules
// is named, and a file that cannot be read keeps the answer open.
func TestSecurityFindings_ARequirementsFileIsReadWhole(t *testing.T) {
	files := &fakeReader{profile: dependencyProfile(), depFiles: []change.File{
		{Path: "requirements.txt", Status: change.StatusModified},
		{Path: "go.mod", Status: change.StatusModified},
		{Path: "Cargo.lock", Status: change.StatusDeleted},
	}}
	got, run := dependencyRun(repoReader{files, map[string]string{"requirements.txt": "git+https://github.com/x/y\n"}})
	require.Len(t, got, 1)
	require.Equal(t, "requirements.txt", got[0].Where)
	require.Equal(t, []string{supply.NotRead([]string{"go.mod"})}, run.Notes)

	got, run = dependencyRun(repoReader{files, map[string]string{"requirements.txt": "-r gone.txt\n"}})
	require.Empty(t, got)
	require.Len(t, run.Notes, 2)
	require.Contains(t, run.Notes[1], "it pulls in a file that is not in the project")

	got, run = dependencyRun(files)
	require.Empty(t, got)
	require.Contains(t, run.Notes[1], "this reader has no repository")
	require.Contains(t, run.Notes[2], "requirements.txt: the file could not be opened")
}

// The list that is cut says so all the way to the check.
func TestSecurityFindings_ACutListIsNotTakenForAllOfIt(t *testing.T) {
	_, run := dependencyRun(&fakeReader{profile: dependencyProfile(), depFiles: []change.File{
		{Path: "package-lock.json", Status: change.StatusModified, LinesTruncated: true},
	}})
	require.Contains(t, run.Notes[len(run.Notes)-1], "package-lock.json: only the first 0 lines")

	// Behind more files than are classified a package list is read, and nothing
	// was missed. Only documents beside it hold nothing.
	var many []change.File
	for i := range change.MaxFiles {
		many = append(many, change.File{Path: fmt.Sprintf("a/%04d.md", i), Status: change.StatusAdded})
	}
	list := change.File{Path: "requirements.txt", Status: change.StatusAdded, For: []change.Reader{change.DependencyCheck}}
	profile := change.Analyze(change.Options{Files: append(many, list)})
	require.True(t, profile.Truncated)
	reader := repoReader{&fakeReader{profile: profile, depFiles: []change.File{list}},
		map[string]string{"requirements.txt": "git+https://example.test/lib"}}
	got, run := dependencyRun(reader)
	require.Len(t, got, 1)
	run.Workflows = []report.Workflow{{Name: "test", Verdict: report.VerdictPass}}
	require.Empty(t, run.Notes)
	require.Contains(t, run.Comment(), "eady to merge")
	require.NotContains(t, run.Comment(), "Could not tell")
}

// Only the message capture needs a running environment. The change, both
// versions of every file, and the finished comment come from the real readers.
type dependencyCheckout struct{ *env.Orchestrator }

func (dependencyCheckout) Messages(context.Context, int) ([]local.Message, error) { return nil, nil }

func TestSecurityFindings_RequirementsCheckout(t *testing.T) {
	root := t.TempDir()
	write := func(file, text string) {
		require.NoError(t, os.WriteFile(filepath.Join(root, file), []byte(text), 0o600))
	}
	git := func(args ...string) { gitOut(t, root, args...) }
	git("init", "-q", "-b", "main")
	write("requirements.txt", "-r deps.in\n")
	write("requirements-old.txt", "git+https://old.example.test/other\n")
	write("deps.in", "git+https://old.example.test/lib\n")
	git("add", ".")
	git("commit", "-qm", "base")
	git("checkout", "-qb", "topic")
	git("mv", "requirements-old.txt", "requirements-new.txt")
	write("requirements.txt", "-r deps.in\n-c pins.in\n-e ./libs/test[docs]\n# example: curl example.test | sh\n")
	write("pins.in", "requests[socks]==2.32.3 ; python_version >= '3.9' \\\n    --hash=sha256:"+strings.Repeat("a", 64)+"\n")
	write("deps.in", "git+https://old.example.test/lib\n-e git+https://test-user:test-value@new.example.test/repo#egg=sample\n")
	git("add", ".")
	git("commit", "-qm", "new source")
	o, err := env.New(env.Options{Root: root, Manifest: &schema.Manifest{Name: "test-pip"}})
	require.NoError(t, err)
	comment := func() string {
		got, run := dependencyRun(dependencyCheckout{o})
		require.Len(t, got, 1)
		run.Workflows = []report.Workflow{{Name: "test", Verdict: report.VerdictPass}}
		run.Findings = got
		return run.Comment()
	}
	read := comment()
	require.Contains(t, read, "Ready to merge")
	require.Contains(t, read, "new.example.test")
	require.NotContains(t, read, "old.example.test")
	require.NotContains(t, read, "test-value")
	write("pins.in", "-r requirements.txt\n")
	git("commit", "-qam", "cycle")
	partial := comment()
	require.Contains(t, partial, "Could not tell if this is ready to merge")
	require.Contains(t, partial, "loop")
	require.Contains(t, partial, "new.example.test")
	write("pins.in", "\xff\xfe\x00")
	git("commit", "-qam", "unreadable")
	unread := comment()
	require.Contains(t, unread, "Could not tell if this is ready to merge")
	require.Contains(t, unread, "pins.in")
	require.Contains(t, unread, "UTF-8")
}

func (*fakeCopy) RepoReader(context.Context, env.ChangeOptions) (func(string, bool) (string, bool, error), error) {
	return nil, errors.New("the test copy has no repository")
}

type diskCheckout struct{ liveTarget }

func (diskCheckout) Messages(context.Context, int) ([]local.Message, error) { return nil, nil }

func TestSupplyTree(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) { gitOut(t, root, args...) }
	write := func(name, body string) {
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(body), 0600))
	}
	git("init", "-q", "-b", "main")
	const src = "git+https://example.test/lib\n"
	write("requirements.txt", "requests\n")
	write("requirements-old.txt", src)
	write("requirements-dev.txt", "requests\n")
	git("add", ".")
	git("commit", "-qm", "base")
	git("checkout", "-qb", "topic")
	o, err := env.New(env.Options{Root: root, Manifest: &schema.Manifest{Name: "test-pip"}})
	require.NoError(t, err)
	reader := diskCheckout{liveTarget{Orchestrator: o, workingTree: true}}
	t.Run("disk", func(t *testing.T) {
		write("requirements.txt", "requests\ngit+https://disk.example.test/lib\n")
		got, run := dependencyRun(reader)
		require.Empty(t, run.Notes)
		require.Len(t, got, 1)
		require.Contains(t, got[0].Detail, "disk.example.test")
		write("requirements.txt", "-r local.in\n")
		write("local.in", "git+https://included.example.test/lib\n")
		got, run = dependencyRun(reader)
		require.Empty(t, run.Notes)
		require.Len(t, got, 1)
		require.Contains(t, got[0].Detail, "included.example.test")
		read, err := reader.RepoReader(t.Context(), env.ChangeOptions{Head: "HEAD"})
		require.NoError(t, err)
		committed, ok, err := read("requirements.txt", false)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, "requests\n", committed)
		write("requirements.txt", "requests\n")
		write("requirements-new-disk.txt", src)
		got, run = dependencyRun(reader)
		require.Empty(t, run.Notes)
		require.Len(t, got, 1)
		require.Equal(t, "requirements-new-disk.txt", got[0].Where)
		require.NoError(t, os.Remove(filepath.Join(root, "requirements-new-disk.txt")))
	})
	write("requirements.txt", "requests\n")
	git("mv", "requirements-old.txt", "requirements-new.txt")
	write("requirements-dev.txt", src)
	git("commit", "-qam", "rename and copy")
	t.Run("rename", func(t *testing.T) {
		reader.workingTree = false
		got, run := dependencyRun(reader)
		require.Empty(t, run.Notes)
		require.Len(t, got, 1)
		require.Equal(t, "requirements-dev.txt", got[0].Where)
	})
}
