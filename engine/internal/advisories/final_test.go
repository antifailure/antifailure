package advisories

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIndependentRequirementRoot(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, pypi, advisory("PYSEC-1", pypi, "bad", "2.0"))
	r := newRepo(t)
	r.write("a/requirements.txt", "bad==1.0\n")
	r.branch()
	r.write("b/requirements.txt", "-c ../a/requirements.txt\n")
	r.commit()
	probe(r, o).is(KeyBefore)
}

func TestTrackedFileAbsent(t *testing.T) {
	t.Parallel()
	for _, file := range []string{"pins.in", "package-lock.json", "go.mod", acceptedFile} {
		t.Run(file, func(t *testing.T) {
			r := newRepo(t)
			if file == "pins.in" {
				r.write("requirements.txt", "-r pins.in\n")
			}
			r.write(file, "x\n")
			r.branch()
			require.NoError(t, os.Remove(filepath.Join(r.dir, file)))
			require.Contains(t, probe(r, newOSV(t)).is(KeyNotChecked)[0].Detail, file)
		})
	}
}

func TestIncompleteRequirementsComparison(t *testing.T) {
	t.Parallel()
	for _, side := range []string{"base", "head", "missing"} {
		t.Run(side, func(t *testing.T) {
			o := newOSV(t)
			o.publish(t, pypi, advisory("PYSEC-1", pypi, "bad", "2.0"))
			r := newRepo(t)
			r.write("requirements.txt", "-r old.in\n")
			switch side {
			case "base":
				r.write("old.in", "-r 'oops\n")
			case "head":
				r.write("old.in", "fine==1.0\n")
			}
			r.branch()
			r.write("requirements.txt", "-r new.in\n")
			r.write("new.in", "bad==1.0\n")
			if side == "head" {
				r.write("requirements.txt", "-r new.in\n-r gone.in\n")
			}
			r.commit()
			out := probe(r, o)
			if side == "head" {
				out.is(KeyBrought, KeyNotChecked)
			} else {
				out.is(KeyNotChecked)
			}
		})
	}
}

func TestWorkspaceChangesComparison(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, golang, advisory("GO-1", golang, "example.com/bad", "1.1.0"))
	r := newRepo(t)
	r.write("go.work", "go 1.26\nuse ./app\nreplace example.com/bad => example.com/fixed/v2 v2.0.0\n")
	r.write("app/go.mod", "module m\ngo 1.26\n")
	r.branch()
	r.write("app/go.mod", "module m\ngo 1.26\nrequire example.com/bad v1.0.0\n")
	r.commit()
	probe(r, o).is(KeyNotChecked)
}

func TestAcceptanceBeforeInstall(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.branch2()
	r.write(acceptedFile, accept("GHSA-1", "bad", "2027-01-01", "Reviewed."))
	r.commit()
	o := newOSV(t)
	probe(r, o).is(KeyAccepted)
	require.Equal(t, titles[KeyAccepted], probe(r, o).is(KeyAccepted)[0].Title)
	// With no base nobody knows whose decision it was.
	r.git("branch", "-D", "main")
	require.NotContains(t, probe(r, o).is(KeyAccepted)[0].Title, "This change")
	r.git("checkout", "-q", "-B", "main")
	probe(r, o).is()
}

func TestLaterReleaseCanBeVulnerableAgain(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, npm, strings.Replace(advisory("GHSA-1", npm, "bad", "1.0.5"), `{"fixed":"1.0.5"}`, `{"fixed":"1.0.5"},{"introduced":"2.0.0"},{"fixed":"2.0.5"}`, 1))
	r := newRepo(t)
	r.branch2()
	r.write("package-lock.json", npmLock("bad@1.0.4"))
	r.commit()
	require.NotContains(t, probe(r, o).is(KeyBrought)[0].Fix, "1.0.5 or later")
}

func TestIncludeShowsOnlyHost(t *testing.T) {
	t.Parallel()
	for _, address := range []string{"https://example.test/private/abc123xyz789/requirements.txt", "https://user:pass@example.test:443/private?a=b#x"} {
		require.Equal(t, "example.test", includeName(address))
	}
}

func TestFindingHidesAddresses(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.branch2()
	r.write(acceptedFile, accept("GHSA-1", "bad", "2027-01-01", "See https://example.test/private/id for details."))
	r.write("package-lock.json", npmLock("bad@1.0.0"))
	r.commit()
	o := newOSV(t)
	o.publish(t, npm, advisory("GHSA-1", npm, "bad", "2.0.0"))
	require.Contains(t, probe(r, o).is(KeyAccepted)[0].Detail, "See example.test for details.")
}
