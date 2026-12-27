package advisories

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOnlyExactNpmVersionsAreCompared(t *testing.T) {
	t.Parallel()
	for _, v := range []string{"1", "1.2", "01.2.3", "1.0.0-01", "1.0.0-?", "1.0.0+", "1.0.0+build..1"} {
		t.Run(v, func(t *testing.T) {
			o := newOSV(t)
			o.publish(t, npm, advisory("GHSA-1", npm, "bad", "2.0.0"))
			r := newRepo(t)
			r.branch2()
			r.write("package-lock.json", npmLock("bad@"+v))
			r.commit()
			probe(r, o).is(KeyNotChecked)
		})
	}
}

func TestAnUnreadableBaseVersionCannotProveAnIntroduction(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, npm, advisory("GHSA-1", npm, "bad", "2.0.0"))
	r := newRepo(t)
	r.write("package-lock.json", npmLock("bad@latest"))
	r.branch()
	r.write("package-lock.json", npmLock("bad@1.0.0"))
	r.commit()
	probe(r, o).is(KeyNotChecked)
}

func TestOneMoveCannotExcuseTwoProjects(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, npm, advisory("GHSA-1", npm, "bad", "2.0.0"))
	r := newRepo(t)
	r.write("package-lock.json", npmLock("bad@1.0.0"))
	r.branch()
	r.git("rm", "package-lock.json")
	for _, dir := range []string{"a", "b"} {
		r.write(dir+"/package-lock.json", npmLock("bad@1.0.0"))
	}
	r.commit()
	probe(r, o).is(KeyBrought, KeyBefore)
}

func TestIncompleteDatabaseIsNotClean(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, npm, `{"id":"GHSA-1"}`, advisory("GHSA-other", npm, "other", "2.0.0"))
	r := newRepo(t)
	r.branch2()
	r.write("package-lock.json", npmLock("bad@1.0.0"))
	r.commit()
	probe(r, o).is(KeyNotChecked)
}

func TestPrivateIncludeAddressStaysOutOfReports(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.branch2()
	r.write("requirements.txt", "-r https://example.com/r.txt?token=private-value\n")
	r.commit()
	require.NotContains(t, probe(r, newOSV(t)).markdown(), "private-value")
}

func TestAnUnknownRangeDoesNotCoverEveryRelease(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, npm, strings.Replace(advisory("GHSA-1", npm, "bad", ""), "SEMVER", "UNKNOWN", 1))
	r := newRepo(t)
	r.branch2()
	r.write("package-lock.json", npmLock("bad@1.0.0"))
	r.commit()
	probe(r, o).is(KeyNotChecked)
}

func TestAForkIsNotTheRegistryRelease(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, npm, advisory("GHSA-1", npm, "y", "2.0.0"))
	r := newRepo(t)
	r.branch2()
	r.write("package-lock.json", npmFrom("git+https://example.com/fork.git#v1"))
	r.commit()
	probe(r, o).is(KeyNotCovered)
}

func TestAnUnusedConstraintDoesNotInstallAPackage(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, pypi, advisory("PYSEC-1", pypi, "bad", "2.0"))
	r := newRepo(t)
	r.branch2()
	r.write("requirements.txt", "fine\n-c limits.in\n")
	r.write("limits.in", "fine==1.0\nbad==1.0\n")
	r.commit()
	probe(r, o).is()
}

func TestAWrongDatabaseIsNotClean(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, npm, advisory("GHSA-1", pypi, "bad", "2.0"))
	r := newRepo(t)
	r.branch2()
	r.write("package-lock.json", npmLock("bad@1.0.0"))
	r.commit()
	probe(r, o).is(KeyNotChecked)
}

func TestAnEventWithTwoBoundsIsNotAVersion(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, npm, strings.Replace(advisory("GHSA-1", npm, "bad", ""), `"introduced":"0"`, `"introduced":"1","fixed":".0.0"`, 1))
	r := newRepo(t)
	r.branch2()
	r.write("package-lock.json", npmLock("bad@1.0.0"))
	r.commit()
	probe(r, o).is(KeyNotChecked)
}

func TestTheDatabaseCannotRedirectTheCheck(t *testing.T) {
	t.Parallel()
	o, other := newOSV(t), newOSV(t)
	o.before = func(w http.ResponseWriter, r *http.Request) bool {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusFound)
		return true
	}
	r := newRepo(t)
	r.branch2()
	r.write("package-lock.json", npmLock("bad@1.0.0"))
	r.commit()
	out := probe(r, o)
	require.Empty(t, other.seen)
	out.is(KeyNotChecked)
}
