package env

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// A golden masked by the old defaults holds text as production had it. The same
// rules must not give it the identity a golden has now.
func TestRulesHash_ChangesWithTheBuiltInDecisions(t *testing.T) {
	require.Equal(t, 9, masking.DefaultsVersion)
	for _, rules := range [][]masking.Rule{nil, {{Column: "email", Transform: "email"}}} {
		require.NotEqual(t, rulesHashOf(rules, 1), rulesHash(rules))
		require.NotEqual(t, rulesHashOf(rules, 2), rulesHash(rules))
		require.NotEqual(t, rulesHashOf(rules, 3), rulesHash(rules))
		require.NotEqual(t, rulesHashOf(rules, 4), rulesHash(rules))
		require.NotEqual(t, rulesHashOf(rules, 5), rulesHash(rules))
		require.NotEqual(t, rulesHashOf(rules, 6), rulesHash(rules))
		require.NotEqual(t, rulesHashOf(rules, 7), rulesHash(rules))
		require.NotEqual(t, rulesHashOf(rules, 8), rulesHash(rules))
		require.NotEqual(t, rulesHashOf(rules, 1), rulesHashOf(rules, 2))
		require.Len(t, rulesHash(rules), 16)
	}
	// What a project with no masking.yaml recorded until now, as provenance.go
	// quotes it. If this moves, no old golden is recognised.
	require.Equal(t, "74234e98afe7498f", rulesHashOf(nil, 1))
	// And under version 2, until names in phone and code columns were replaced.
	require.Equal(t, "7aef5c1b7ebe7606", rulesHashOf(nil, 2))
}

func TestGoldenFromOldDefaults_IsNamedAndNotUsed(t *testing.T) {
	o := &Orchestrator{opts: Options{Root: t.TempDir(), Manifest: &schema.Manifest{Name: "shop"}}}
	now, err := o.GoldenIdentity()
	require.NoError(t, err)
	identities := o.oldGoldenIdentities()
	require.Len(t, identities, 2*masking.DefaultsVersion-1, "each with the sessions of real people and without")
	require.Len(t, leftByDefaults, masking.DefaultsVersion-1, "every earlier version says what it left")
	seen := map[madeBefore]string{}
	for old, made := range identities {
		require.NotEqual(t, old, now)
		goldens := []provider.GoldenVersion{{ID: "gv_other", Verified: true, Provenance: "gp1-somebody"}, {ID: "gv_old", Verified: true, Provenance: old}}
		picked, _ := pickGolden(goldens, now)
		require.Empty(t, picked, "a golden that still holds the text is not branched")
		said := o.goldenFromOldDefaults(goldens, "", "")
		require.ErrorContains(t, said, "gv_old")
		require.ErrorContains(t, said, leftByDefaults[made.defaults])
		require.Equal(t, !made.sessions, strings.Contains(said.Error(), "did not remove the sessions of real people"))
		var coded *aferrors.Error
		require.True(t, aferrors.As(said, &coded))
		require.Contains(t, coded.NextStep(), "af golden refresh")
		require.NoError(t, o.goldenFromOldDefaults(goldens[:1], "", ""), "another project's golden is not ours to talk about")

		// A store beside the database keeps its own goldens under its own name.
		require.NoError(t, o.goldenFromOldDefaults(goldens, "events", ""))
		goldens[1].Provenance = old + ":events"
		beside := o.goldenFromOldDefaults(goldens, "events", "")
		require.ErrorContains(t, beside, "gv_old")
		require.ErrorContains(t, beside, leftByDefaults[made.defaults])
		require.NotContains(t, beside.Error(), "did not remove", "a new copy of it has them as well")
		require.NotContains(t, beside.Error(), "which .", "it says why")
		require.NoError(t, o.goldenFromOldDefaults(goldens, "", ""))

		// Only this one is marked, so a sweep counts it as this project's and no other.
		goldens[1].Provenance = old
		o.MarkOldGoldens(goldens)
		require.Equal(t, []bool{false, true}, []bool{goldens[0].FromOlderAF, goldens[1].FromOlderAF})
		seen[made] = old
	}
	require.Len(t, seen, len(identities))
}

type oldCopy struct {
	*countingDatabase
	provenance string
}

func (c oldCopy) ListGoldens(context.Context) ([]provider.GoldenVersion, error) {
	return []provider.GoldenVersion{{ID: "gv_old", Verified: true, Provenance: c.provenance}}, nil
}

// af up says why there is nothing to use, and what to run, instead of counting the old
// copy as somebody else's.
func TestUp_ACopyFromOldDefaultsIsNotCalledSomebodyElses(t *testing.T) {
	o, s, prov := refreshFixture(t, &schema.Database{SourceURLEnv: "PRODUCTION_DATABASE_URL"}, nil)
	writeDotEnv(t, o.opts.Root, "PRODUCTION_DATABASE_URL=postgres://reader:secret@db.internal:5432/app\n")
	identities := o.oldGoldenIdentities()
	for old, made := range identities {
		s.dbProv = oldCopy{prov, old}
		_, _, _, _, _, err := o.database(t.Context(), s)
		require.Equal(t, aferrors.AFMSK001, codeOf(err))
		require.ErrorContains(t, err, made.left(""))
	}
	require.Zero(t, prov.refreshes, "production is read only when somebody asks for it")
}

// A machine that only pulls copies has no production database. It is told that the copy
// is old and what to do about it there, and not to set the variable.
func TestUp_AMachineWithoutProductionIsToldThatItsCopyIsOld(t *testing.T) {
	db := &schema.Database{SourceURLEnv: "PRODUCTION_DATABASE_URL"}
	said := func() string {
		o, s, prov := refreshFixture(t, db, map[string]string{"AF_TEST_STORE": t.TempDir()})
		for old := range o.oldGoldenIdentities() {
			s.dbProv = oldCopy{prov, old}
		}
		_, _, _, _, _, err := o.database(t.Context(), s)
		require.Equal(t, aferrors.AFMSK001, codeOf(err), "%v", err)
		var coded *aferrors.Error
		require.True(t, aferrors.As(err, &coded))
		return coded.NextStep()
	}
	require.Contains(t, said(), "Set PRODUCTION_DATABASE_URL here, then run 'af golden refresh'.")
	db.Golden = &schema.Golden{Storage: schema.StorageLocal, StorageURL: "AF_TEST_STORE"}
	require.Contains(t, said(), "on the machine that publishes, then 'af golden pull' here")

	// An address that cannot be read is still the first thing to repair.
	o, s, prov := refreshFixture(t, db, map[string]string{"PRODUCTION_DATABASE_URL": "postgres://reader:se/cret@db.internal:5432/app"})
	for old := range o.oldGoldenIdentities() {
		s.dbProv = oldCopy{prov, old}
	}
	_, _, _, _, _, err := o.database(t.Context(), s)
	require.Equal(t, aferrors.AFDB024, codeOf(err))
}

// A comparison that is pinned to an old copy was told to run again, which it could do for ever.
func TestUp_AComparisonPinnedToAnOldCopyIsToldToReplaceTheAppCopy(t *testing.T) {
	o, s, prov := refreshFixture(t, &schema.Database{}, nil)
	o.opts.PinGolden = "gv_old"
	for old := range o.oldGoldenIdentities() {
		s.dbProv = oldCopy{prov, old}
	}
	_, _, _, _, _, err := o.database(t.Context(), s)
	require.Equal(t, aferrors.AFORC009, codeOf(err))
	var coded *aferrors.Error
	require.True(t, aferrors.As(err, &coded))
	require.Contains(t, coded.NextStep(), "Run 'af down', then 'af up'")
}

// An app copy that is up keeps the database it has, and says that it is an old one, also
// when a new copy is there and af up would have used that.
func TestUp_AnAppCopyThatKeepsAnOldCopySaysSo(t *testing.T) {
	const swap = "Run 'af down', then 'af up'."
	source := &schema.Database{SourceURLEnv: "PRODUCTION_DATABASE_URL"}
	published := &schema.Database{SourceURLEnv: "PRODUCTION_DATABASE_URL", Golden: &schema.Golden{Storage: schema.StorageLocal, StorageURL: "AF_TEST_STORE"}}
	for name, c := range map[string]struct {
		db          *schema.Database
		keep, isNew bool
		has         bool // this machine has the address of production
		want        string
	}{
		"mended, a new copy is there":     {keep: true, isNew: true, want: "names. " + swap},
		"af up, a new copy is there":      {isNew: true, want: "names. " + swap},
		"new copy there, with production": {db: source, keep: true, isNew: true, want: "names. " + swap},
		// af down would take a working app copy away, and af up would then refuse.
		"no new copy":                      {db: source, keep: true, has: true, want: "names. Run 'af golden refresh' to make a new one. When it is there: " + swap},
		"no new copy, no production here":  {db: source, keep: true, want: "names. Set PRODUCTION_DATABASE_URL here, then run 'af golden refresh'. When it is there: " + swap},
		"no new copy, one can be pulled":   {db: published, keep: true, want: "then 'af golden pull' here. When it is there: " + swap},
		"no new copy, no production named": {keep: true, want: "names. " + swap},
	} {
		o, s, said, _ := emptySourceFixture(t, c.db)
		if c.has {
			writeDotEnv(t, o.opts.Root, "PRODUCTION_DATABASE_URL=postgres://reader:secret@db.internal:5432/app\n")
		}
		getenv, store := o.opts.Getenv, t.TempDir()
		o.opts.Getenv = func(k string) string {
			if k == "AF_TEST_STORE" {
				return store
			}
			return getenv(k)
		}
		s.keep = c.keep
		now := "gp1-somebody"
		if c.isNew {
			var err error
			now, err = o.GoldenIdentity()
			require.NoError(t, err)
		}
		for old := range o.oldGoldenIdentities() {
			s.dbProv = stillOld{InMemoryDatabase: fakes.NewInMemoryDatabase(), env: o.envID, provenance: old, now: now}
		}
		_, _, _, _, _, _ = o.database(t.Context(), s)
		all := strings.Join(*said, "\n")
		require.Contains(t, all, "The database of this app copy was made from a copy by an earlier version of af and can hold real people's sessions and "+"names", name)
		require.Contains(t, all, c.want, name)
	}
}

// stillOld has a new copy, and an environment that was made from the old one.
type stillOld struct {
	*fakes.InMemoryDatabase
	env, provenance, now string
}

func (d stillOld) ListGoldens(context.Context) ([]provider.GoldenVersion, error) {
	return []provider.GoldenVersion{{ID: "gv_new", Verified: true, Provenance: d.now}, {ID: "gv_old", Verified: true, Provenance: d.provenance}}, nil
}

func (d stillOld) Inventory(context.Context) ([]provider.Resource, error) {
	return []provider.Resource{{Kind: "branch", EnvID: d.env, Labels: map[string]string{"golden": "gv_old"}}}, nil
}

func (d stillOld) Branch(context.Context, string, string) (provider.Branch, error) {
	return provider.Branch{EnvID: d.env, From: "gv_old", ProviderRef: "branch"}, nil
}

func TestMaskedByDefaultNote_NamesTheColumnsAndTheWayToKeepOne(t *testing.T) {
	require.Empty(t, maskedByDefaultNote(nil))
	note := maskedByDefaultNote([]string{"public.orders.status"})
	require.Contains(t, note, "public.orders.status")
	require.Contains(t, note, "af mask decide public.orders.status preserve --why")

	many := strings.Split(strings.Repeat("public.t.c,", 40), ",")[:40]
	note = maskedByDefaultNote(many)
	require.Contains(t, note, "28 more")
}
