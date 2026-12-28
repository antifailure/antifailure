package advisories

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
)

func TestUnreadIncludeScope(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, base, head, old, now string
		uncertain                  bool
	}{
		{"same", "-r old.in", "-r old.in", "-r 'oops", "-r 'oops", false},
		{"changed", "-r old.in", "-r old.in", "-r 'oops", "-r 'other", true},
		{"absent", "-r old.in", "-r old.in", "", "", false},
		{"constraint", "-c old.in", "", "-r 'oops", "", false},
		{"new gap", "", "-r old.in", "", "-r 'oops", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := newOSV(t)
			o.publish(t, pypi, advisory("PYSEC-1", pypi, "bad", "2.0"))
			r := newRepo(t)
			r.write("requirements.txt", tc.base+"\n")
			if tc.old != "" {
				r.write("old.in", tc.old+"\n")
			}
			r.branch()
			r.write("requirements.txt", tc.head+"\nbad==1.0\n")
			if tc.now != "" {
				r.write("old.in", tc.now+"\n")
			}
			r.commit()
			out := probe(r, o)
			switch {
			case tc.uncertain:
				out.is(KeyNotChecked, KeyNotChecked)
			case tc.head == "":
				out.is(KeyBrought)
			default:
				out.is(KeyBrought, KeyNotChecked)
			}
		})
	}
}

func TestConflictScope(t *testing.T) {
	t.Parallel()
	for _, side := range []string{"base", "head"} {
		t.Run(side, func(t *testing.T) {
			o := newOSV(t)
			o.publish(t, npm, advisory("GHSA-1", npm, "bad", "2.0.0"), advisory("GHSA-2", npm, "other", "2.0.0"))
			r := newRepo(t)
			conflict := func(lock string) string {
				return strings.Replace(lock, `"node_modules/other":{`, `"node_modules/other":{"Version":"9.0.0",`, 1)
			}
			before, after := npmLock("other@3.0.0"), npmLock("bad@1.0.0", "other@1.0.0")
			if side == "base" {
				before = conflict(before)
			} else {
				after = conflict(after)
			}
			r.write("package-lock.json", before)
			r.branch()
			r.write("package-lock.json", after)
			r.commit()
			want := []report.PolicyKey{KeyBrought, KeyNotChecked}
			if side == "head" {
				// Both pins were read and matched. The extra field is a separate gap.
				want = []report.PolicyKey{KeyBrought, KeyBrought, KeyNotChecked}
			}
			got := probe(r, o).is(want...)
			require.Contains(t, got[0].Detail, "bad 1.0.0")
		})
	}
}

func TestMultipleWorkspaceReplacements(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, golang, advisory("GO-1", golang, "example.com/a", "1.1.0"), advisory("GO-2", golang, "example.com/b", "1.1.0"), advisory("GO-3", golang, "example.com/c", "1.1.0"))
	r := newRepo(t)
	r.write("go.work", "go 1.26\nuse .\nreplace example.com/a => ./a\nreplace example.com/b => ./b\nreplace example.com/c v1.2.0 => ./c\n")
	r.write("go.mod", "module m\ngo 1.26\n")
	r.branch()
	r.write("go.mod", "module m\ngo 1.26\nrequire example.com/a v1.0.0\nrequire example.com/b v1.0.0\nrequire example.com/c v1.0.0\n")
	r.commit()
	got := probe(r, o).is(KeyBrought, KeyNotChecked)
	require.Contains(t, got[0].Detail, "example.com/c ")
}

func TestUsedExceptionsStayVisible(t *testing.T) {
	t.Parallel()
	for _, n := range []int{1, maxNamed + 2} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			o := newOSV(t)
			r := newRepo(t)
			r.branch2()
			var rows, records []string
			for i := range maxNamed + n {
				id := fmt.Sprintf("GHSA-%03d", i)
				rows = append(rows, strings.TrimPrefix(accept(id, "bad", "2027-01-01", "Reviewed."), "allow:\n"))
				if i >= maxNamed {
					records = append(records, advisory(id, npm, "bad", "2.0.0"))
				}
			}
			o.publish(t, npm, records...)
			r.write(acceptedFile, "allow:\n"+strings.Join(rows, ""))
			r.write("package-lock.json", npmLock("bad@1.0.0"))
			r.commit()
			detail := probe(r, o).is(KeyAccepted)[0].Detail
			require.True(t, strings.HasPrefix(detail, "It accepts GHSA-010 "), detail)
			for i := range n {
				require.Contains(t, detail, fmt.Sprintf("GHSA-%03d ", maxNamed+i))
			}
		})
	}
}

func TestDeletedConstraintCannotExcuseNewRoot(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, pypi, advisory("PYSEC-1", pypi, "bad", "2.0"))
	r := newRepo(t)
	r.write("requirements.txt", "-c requirements-dev.txt\n")
	r.write("requirements-dev.txt", "-r 'oops\n")
	r.branch()
	r.git("rm", "requirements-dev.txt")
	r.write("requirements.txt", "fine==1.0\n")
	r.write("app/requirements.txt", "bad==1.0\n")
	r.commit()
	probe(r, o).is(KeyBrought)
}

func TestFormerConstraintBecomesRoot(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, pypi, advisory("PYSEC-1", pypi, "bad", "2.0"))
	r := newRepo(t)
	r.write("requirements.txt", "-c requirements-dev.txt\n")
	r.write("requirements-dev.txt", "-r 'oops\n")
	r.branch()
	r.write("requirements.txt", "fine==1.0\n")
	r.write("requirements-dev.txt", "bad==1.0\n")
	r.commit()
	probe(r, o).is(KeyBrought)
}

func TestReplacementOnBaseOnly(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, golang, advisory("GO-1", golang, "example.com/bad", "1.1.0"))
	r := newRepo(t)
	r.write("go.work", "go 1.26\nuse .\nreplace example.com/bad v1.2.0 => ./local\n")
	r.write("go.mod", "module m\ngo 1.26\nrequire example.com/bad v1.2.0\n")
	r.branch()
	r.write("go.mod", "module m\ngo 1.26\nrequire example.com/bad v1.0.0\n")
	r.commit()
	probe(r, o).is(KeyNotChecked)
}
