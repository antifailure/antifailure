package advisories

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestConstraintWithRequirementsName(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, pypi, advisory("PYSEC-1", pypi, "bad", "2.0"))
	r := newRepo(t)
	r.branch2()
	r.write("requirements.txt", "-c requirements-dev.txt\n")
	r.write("requirements-dev.txt", "bad==1.0\n")
	r.commit()
	probe(r, o).is()
}

func TestSharedRequirementsInAnotherProject(t *testing.T) {
	t.Parallel()
	for _, body := range []string{"bad==1.0\n", "bad>=1\n"} {
		t.Run(body, func(t *testing.T) {
			o := newOSV(t)
			o.publish(t, pypi, advisory("PYSEC-1", pypi, "bad", "2.0"))
			r := newRepo(t)
			r.write("shared.in", body)
			r.write("a/requirements.txt", "-r ../shared.in\n")
			r.write("b/requirements.txt", "# empty\n")
			r.branch()
			r.write("b/requirements.txt", "-r ../shared.in\n")
			r.commit()
			if strings.Contains(body, "==") {
				probe(r, o).is(KeyBrought, KeyBefore)
			} else {
				probe(r, o).is(KeyNotCovered)
			}
		})
	}
}

func TestYarnGitRevisionChanges(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	const entry = "# yarn lockfile v1\n\nbad@repo:\n  version \"1.0.0\"\n  resolved \"git+https://example.com/repo.git#"
	r.write("yarn.lock", entry+"abc\"\n")
	r.branch()
	r.write("yarn.lock", entry+"def\"\n")
	r.commit()
	probe(r, newOSV(t)).is(KeyNotCovered)
}

func TestPnpmForkWithSnapshots(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, npm, advisory("GHSA-1", npm, "bad", "2.0.0"))
	r := newRepo(t)
	r.branch2()
	r.write("pnpm-lock.yaml", "lockfileVersion: '9.0'\npackages:\n  bad@1.0.0:\n    resolution: {tarball: https://example.com/fork.tgz}\nsnapshots:\n  bad@1.0.0: {}\n  bad@1.0.0(peer@1.0.0): {}\n")
	r.commit()
	probe(r, o).is(KeyNotCovered)
}

func TestUncoveredMoveOnlyOnce(t *testing.T) {
	t.Parallel()
	for file, body := range map[string]string{
		"requirements.txt":  "loose>=1\n",
		"package-lock.json": npmFrom("git+https://example.com/repo.git#abc"),
		"go.mod":            "module m\ngo 1.16\nrequire example.com/x v1.0.0\n",
	} {
		t.Run(file, func(t *testing.T) {
			r := newRepo(t)
			r.write(file, body)
			r.branch()
			r.git("rm", file)
			r.write("a/"+file, body)
			r.write("b/"+file, body)
			r.commit()
			probe(r, newOSV(t)).is(KeyNotCovered)
		})
	}
}

func TestUnreadableAdvisoryListAndRange(t *testing.T) {
	t.Parallel()
	for eco, file := range map[string]string{npm: "package-lock.json", pypi: "requirements.txt", golang: "go.mod"} {
		t.Run(eco, func(t *testing.T) {
			name, body := "bad", npmLock("bad@1.0.0")
			if eco == pypi {
				body = "bad==1.0.0\n"
			}
			if eco == golang {
				name = "example.com/bad"
				body = "module m\ngo 1.26\nrequire example.com/bad v1.0.0\n"
			}
			o := newOSV(t)
			o.publish(t, eco, strings.Replace(advisory("GO-1", eco, name, "invalid"), `"ranges":`, `"versions":["garbage"],"ranges":`, 1))
			r := newRepo(t)
			r.branch2()
			r.write(file, body)
			r.commit()
			probe(r, o).is(KeyNotChecked)
		})
	}
}

func TestBaseBlobSizeBeforeRead(t *testing.T) {
	r := newRepo(t)
	r.write("package-lock.json", strings.Repeat(" ", maxLockfile+1))
	r.branch()
	trace := filepath.Join(t.TempDir(), "trace")
	t.Setenv("GIT_TRACE", trace)
	tree, err := commitTree(t.Context(), r.dir, "main")
	require.NoError(t, err)
	files := collect(tree)
	log, err := os.ReadFile(trace)
	require.NoError(t, err)
	require.NotContains(t, string(log), "cat-file blob")
	require.Contains(t, files.failed["package-lock.json"], "larger than 16 MB")
}

func TestAllMissingIncludesCount(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.branch2()
	r.write("requirements.txt", strings.Repeat("-r missing.in\n", 20))
	r.commit()
	finding := probe(r, newOSV(t)).is(KeyNotChecked)[0]
	require.Contains(t, finding.Detail, "and 10 more")
	require.Equal(t, 20, finding.Count)
}
