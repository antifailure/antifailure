package env

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// aNewCopy is a provider that gives one address for whatever it makes, and removes it when
// the refresh fails. One from outside may not ask before it writes.
type aNewCopy struct {
	*fakeDB
	at      string
	asks    bool
	written int
	removed int
}

func (d *aNewCopy) RefreshGolden(ctx context.Context, spec provider.GoldenSpec) (_ provider.GoldenVersion, failed error) {
	defer func() {
		if failed != nil && !errors.Is(failed, provider.ErrKeepDatabase) {
			d.removed++
		}
	}()
	at := secrets.New(d.at)
	if d.asks {
		if err := spec.AskToWrite(ctx, at); err != nil {
			return provider.GoldenVersion{}, err
		}
		d.written++
	}
	if spec.Load != nil {
		if err := spec.Load(ctx, spec.SourceURL, at); err != nil {
			return provider.GoldenVersion{}, err
		}
	}
	return provider.GoldenVersion{ID: "v1"}, spec.Mask(ctx, at)
}

func newCopyAt(t *testing.T, at, production string, asks bool) (*Orchestrator, *session, *aNewCopy) {
	t.Helper()
	db := &aNewCopy{fakeDB: newFakeDB("acmedb"), at: at, asks: asks}
	o := orderFixtureWith(t, db, builtManifest).o
	if production != "" {
		o.opts.Manifest.Database.SourceURLEnv = "PROD_URL"
		o.opts.Secrets = secrets.NewChain(secrets.NewProvidedSource("production", secretsWith(production)))
	}
	s := maskPolicySession(t, o)
	s.dbProv = db
	return o, s, db
}

const pooler = "@aws-0-eu-west-1.pooler.supabase.com:"

const newCopyAddress = "postgres://app:AF_FAKE_PASSWORD@127.0.0.1:1/shop"

// The specs of a refresh and of a seeded copy, each with a seed that leaves a file.
func TestANewCopyThatMayBeProductionIsNeitherWrittenNorDeleted(t *testing.T) {
	const seed = "touch seed-ran"
	for _, asks := range []bool{true, false} {
		for said, production := range map[string]string{
			"has the address of the production database": "postgres://other@localhost:1/shop",
			"could not be compared":                      "postgres://%%",
		} {
			for name, specOf := range map[string]func(*Orchestrator, *session) provider.GoldenSpec{
				"refresh": func(o *Orchestrator, s *session) provider.GoldenSpec {
					return o.refreshGoldenSpec(s, maskEventsKey(t), maskEventsRules(t), "h", provenance{Seed: seed}, secrets.Value{}, &GoldenResult{})
				},
				"seed": func(o *Orchestrator, s *session) provider.GoldenSpec {
					return o.seedGoldenSpec(s, seed, maskEventsKey(t), maskEventsRules(t), "h", "digest")
				},
				"a copy of a part": func(_ *Orchestrator, _ *session) provider.GoldenSpec {
					return provider.GoldenSpec{
						Load: func(context.Context, secrets.Value, secrets.Value) error {
							t.Error("the new copy was loaded")
							return nil
						},
						Mask: func(context.Context, secrets.Value) error { return nil },
					}
				},
			} {
				o, s, db := newCopyAt(t, newCopyAddress, production, asks)
				_, err := o.makeGolden(t.Context(), s, specOf(o, s))
				require.Equal(t, aferrors.AFDB053, codeOf(err), "%s: %v", name, err)
				require.ErrorContains(t, err, said, name)
				require.ErrorContains(t, err, "127.0.0.1:1/shop", "it is named")
				require.NotContains(t, err.Error(), "AF_FAKE_PASSWORD")
				require.Zero(t, db.written, name)
				require.Zero(t, db.removed, "%s: it was deleted", name)
				require.NoFileExists(t, filepath.Join(o.opts.Root, "seed-ran"), name)
			}
		}
	}

	// The control: the same seed does run, and a copy that then fails is removed.
	o, s, db := newCopyAt(t, newCopyAddress, "", true)
	_, err := o.makeGolden(t.Context(), s, o.seedGoldenSpec(s, seed, maskEventsKey(t), maskEventsRules(t), "h", "digest"))
	require.Error(t, err)
	require.NotEqual(t, aferrors.AFDB053, codeOf(err))
	_, err = os.Stat(filepath.Join(o.opts.Root, "seed-ran"))
	require.NoError(t, err)
	require.Equal(t, 1, db.removed)
}

// What an ordinary refresh gives for the two addresses is not held up.
func TestANewCopyThatIsAnotherDatabaseIsMade(t *testing.T) {
	// An address that is not set would be read from these, and it is not one of production.
	for k, v := range map[string]string{"PGHOST": "127.0.0.1", "PGPORT": "1", "PGDATABASE": "shop"} {
		t.Setenv(k, v)
	}
	for name, c := range map[string][2]string{
		"no login of production":        {"", newCopyAddress},
		"another database, same server": {"postgres://app@db.test/shop", "postgres://app@db.test/af_candidate_1"},
		"another port of this machine":  {"postgres://app@localhost:5432/shop", newCopyAddress},
		"a pooler of Supabase":          {"postgres://postgres.prod" + pooler + "6543/postgres", "postgres://postgres@db.copy.supabase.co:5432/postgres"},
		"the project in the options":    {"postgres://postgres" + pooler + "6543/postgres?options=reference%3Dprod", "postgres://postgres@db.copy.supabase.co:5432/postgres"},
	} {
		o, s, db := newCopyAt(t, c[1], c[0], true)
		loaded, masked := 0, 0
		_, err := o.makeGolden(t.Context(), s, provider.GoldenSpec{
			Load: func(context.Context, secrets.Value, secrets.Value) error { loaded++; return nil },
			Mask: func(context.Context, secrets.Value) error { masked++; return nil },
		})
		require.NoError(t, err, name)
		require.Equal(t, []int{1, 1, 1, 0}, []int{db.written, loaded, masked, db.removed}, name)
	}
}

// The command itself, from the settings to the refusal.
func TestRefreshStopsAtAnAddressOfProduction(t *testing.T) {
	o, _, db := newCopyAt(t, newCopyAddress, "postgres://other@localhost:1/shop", true)
	_, err := o.RefreshGolden(t.Context())
	require.Equal(t, aferrors.AFDB053, codeOf(err), "%v", err)
	require.Zero(t, db.written+db.removed)
}

// Every way to a masked copy goes through the one place that compares.
func TestOnlyOnePlaceAsksForAMaskedCopy(t *testing.T) {
	fset, files := parsePackage(t)
	require.Equal(t, []string{"makeGolden"}, sortedKeys(funcsCalling(fset, files, "RefreshGolden", "dbProv")))
	require.ElementsMatch(t, []string{"refreshWithin", "pullWithin", "database", "runSeedAlone"},
		sortedKeys(funcsCalling(fset, files, "makeGolden", "")))
}
