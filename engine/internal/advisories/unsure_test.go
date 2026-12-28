package advisories

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
)

// From 2026-12-26 on, every report of this project said that it could not tell,
// because one advisory about next begins at version 13.0. No change had touched next.
func TestAnAdvisoryWithoutReadableVersionsHoldsOnlyWhoBringsThePackage(t *testing.T) {
	t.Parallel()
	const nobodyKnows = "GHSA-1 about bad"
	noBase := func(f *family, _ *report.Policy) {
		f.opts.Base = func(context.Context) (string, error) { return "", errors.New("no history") }
	}
	for name, c := range map[string]struct {
		before, after string
		alter         []func(*family, *report.Policy)
		holds         bool
	}{
		"here before":              {npmLock("bad@1.0.0"), npmLock("bad@1.0.0", "fine@1.0.0"), nil, false},
		"added":                    {npmLock("fine@1.0.0"), npmLock("bad@1.0.0", "fine@1.0.0"), nil, true},
		"moved to another version": {npmLock("bad@1.0.0"), npmLock("bad@1.1.0"), nil, true},
		"no base to compare with":  {npmLock("bad@1.0.0"), npmLock("bad@1.0.0", "fine@1.0.0"), []func(*family, *report.Policy){noBase}, true},
		"another package":          {npmLock("fine@1.0.0"), npmLock("fine@1.1.0"), nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := newOSV(t)
			o.publish(t, npm, advisory("GHSA-1", npm, "bad", "2.0.0rc1"))
			r := newRepo(t)
			r.write("package-lock.json", c.before)
			r.branch()
			r.write("package-lock.json", c.after)
			r.commit()
			out := probe(r, o, c.alter...)
			if c.holds {
				require.Contains(t, out.is(KeyNotChecked)[0].Detail, "1 advisory whose versions could not be read ("+nobodyKnows+")")
				require.NotContains(t, strings.Join(out.notes, "\n"), nobodyKnows)
				require.Contains(t, out.markdown(), "Could not tell")
				return
			}
			out.is()
			require.Equal(t, strings.Contains(c.after, `/bad"`), strings.Contains(strings.Join(out.notes, "\n"), nobodyKnows), out.notes)
			require.NotContains(t, out.markdown(), "Could not tell")
		})
	}
}

// Two projects can hold one package, and only one of them had it before.
func TestAnUnreadableAdvisoryIsSaidOnceForTwoProjects(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, npm, advisory("GHSA-1", npm, "bad", "2.0.0rc1"))
	r := newRepo(t)
	r.write("a/package-lock.json", npmLock("bad@1.0.0"))
	r.branch()
	r.write("b/package-lock.json", npmLock("bad@1.0.0"))
	r.commit()
	out := probe(r, o)
	require.Contains(t, out.is(KeyNotChecked)[0].Detail, "GHSA-1 about bad")
	require.Empty(t, out.notes)
}

// Of a record that is not even one, nobody can say which package it is about.
func TestARecordThatCannotBeReadAtAllIsNamed(t *testing.T) {
	t.Parallel()
	o := newOSV(t)
	o.publish(t, npm, advisory("GHSA-1", npm, "other", "2.0.0"), "{")
	r := newRepo(t)
	r.write("package-lock.json", npmLock("fine@1.0.0"))
	r.branch()
	r.write("x", "y")
	r.commit()
	require.Contains(t, probe(r, o).is(KeyNotChecked)[0].Detail, "1 advisory in the npm database, which could not be read (GHSA-broken-1)")
}
