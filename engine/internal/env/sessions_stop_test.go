package env

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
	"github.com/antifailure/antifailure/engine/pkg/secret"
)

// stoppedDB gives no address to a run that was stopped, as a hosted provider does.
type stoppedDB struct{ *realDB }

func (d stoppedDB) ConnString(ctx context.Context, b provider.Branch, mode provider.ConnMode) (secret.Value, error) {
	if err := ctx.Err(); err != nil {
		return secret.Value{}, err
	}
	return d.realDB.ConnString(ctx, b, mode)
}

// Without a users table the sessions are emptied once more while the application runs. When
// that does not work the run ends as it does at the two emptyings before. Any other
// failure of the test users leaves the app copy up.
func TestUpEndsWhenSessionsStayBesideTheTestUsers(t *testing.T) {
	const visitor = "personas:\n  - {name: visitor, login: none}\nauth: {sessions: [app_logins]}\n"
	for name, c := range map[string]struct {
		personas                    string
		fails, production, cancels  bool
		ends, kept, degraded, tried bool
	}{
		"a copy goes":                    {personas: visitor, fails: true, ends: true, tried: true},
		"what may be production stays":   {personas: visitor, production: true, ends: true, kept: true},
		"a run that is stopped there":    {personas: visitor, cancels: true, kept: true, tried: true},
		"the test users cannot be made":  {personas: "personas:\n  - {name: owner}\nauth: {adapter: clerk, token_env: T_KEY, sandbox: true, sessions: [app_logins]}\n", kept: true, degraded: true},
		"the ordinary run, for contrast": {personas: visitor, kept: true, tried: true},
	} {
		t.Run(name, func(t *testing.T) {
			isolateGuardRegistry(t)
			url := seedCandidate(t)
			runSQL(t, url, realSessions)
			db := &realDB{fakeDB: newFakeDB("acmedb"), url: url}
			env := orderFixtureWith(t, stoppedDB{db}, builtManifest+c.personas)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			said := &guardLog{}
			env.o.progress = func(line string) {
				said.add(line)
				if c.cancels && strings.Contains(line, "no test user signs in") {
					cancel()
				}
			}
			calls, real := 0, emptySessionsAt
			t.Cleanup(func() { emptySessionsAt = real })
			emptySessionsAt = func(ctx context.Context, at string, rules personas.SessionRules) (personas.EmptiedSessions, error) {
				if calls++; calls > 2 && c.fails {
					return personas.EmptiedSessions{}, errors.New("a lock was not released")
				}
				got, err := real(ctx, at, rules)
				if calls == 2 && c.production {
					(&guardFixture{o: env.o}).productionIs(url)
				}
				return got, err
			}

			result, err := env.o.Up(ctx)
			lines := strings.Join(said.snapshot(), "\n")
			require.Equal(t, c.tried, calls > 2, "the emptying beside the test users")
			if c.ends {
				require.Equal(t, aferrors.AFDB053, codeOf(err), "%v", err)
				require.Contains(t, env.rt.down, env.o.envID)
				require.Contains(t, lines, sessionsStay)
				require.NotContains(t, lines, "the test users could not be created")
			} else {
				require.NoError(t, err)
				require.NotContains(t, env.rt.down, env.o.envID)
				require.NotContains(t, lines, sessionsStay)
				require.Zero(t, countRows(t, url, "app_logins"))
			}
			require.Equal(t, c.kept, len(db.branches) == 1, "%v", db.branches)
			if c.production {
				require.ErrorContains(t, err, doNotDelete)
			}
			require.Equal(t, c.degraded, strings.Contains(strings.Join(result.Degraded, "\n"), "the test users could not be created"), "%v", result.Degraded)
		})
	}
}

// The start failed, and then the sessions could not be emptied. Whoever reads the code of
// the run reads the first one, so that is the sessions. Why it did not start is said too,
// without the row that the migration printed.
func TestSessionsThatStayAfterAFailedStartAreTheError(t *testing.T) {
	isolateGuardRegistry(t)
	did := []string{}
	db := &onceDB{fakeDB: newFakeDB("acmedb"), did: &did}
	env := orderFixtureWith(t, db, builtManifest)
	start := aferrors.Wrap(context.Canceled, aferrors.AFRUN005, "service", "web migration", "code",
		"1\nERROR: null value in column \"plan\" of relation \"orders\" violates not-null constraint\nDETAIL:  Failing row contains (1, ann@customer.test).")
	env.rt.fail = start
	calls, was := 0, emptySessionsAt
	t.Cleanup(func() { emptySessionsAt = was })
	emptySessionsAt = func(context.Context, string, personas.SessionRules) (personas.EmptiedSessions, error) {
		if calls++; calls > 1 {
			return personas.EmptiedSessions{}, errors.New("a lock was not released")
		}
		return personas.EmptiedSessions{}, nil
	}
	_, err := env.o.Up(t.Context())
	require.Equal(t, aferrors.AFDB053, codeOf(err), "%v", err)
	require.ErrorIs(t, err, context.Canceled, "that it was stopped is not lost")
	require.Empty(t, db.branches)

	var coded *aferrors.Error
	require.ErrorAs(t, err, &coded)
	for _, said := range []string{err.Error(), coded.Message(), SafeMigrationStart(err).Error()} {
		require.Contains(t, said, "a lock was not released")
		require.Contains(t, said, "the app copy did not start: AF-RUN-005")
		require.Contains(t, said, "null value in column")
		require.NotContains(t, said, "ann@customer.test")
	}
	require.Equal(t, aferrors.AFDB053, codeOf(SafeMigrationStart(err)))
	require.False(t, StoppedInMigration(err), "no migration is blamed for it")
}

// A refresh that is due can meet an address that may be production. That ends the run, and
// the app copy that is up is not touched. Any other failure goes on with the copy that is
// there, and is said at the end of the run too.
func TestADueRefreshThatMeetsProductionEndsTheRun(t *testing.T) {
	for production, ends := range map[string]bool{
		"postgres://other@localhost:1/shop": true,
		"postgres://app@db.test/shop":       false,
	} {
		isolateGuardRegistry(t)
		did := []string{}
		once := &onceDB{fakeDB: newFakeDB("acmedb"), did: &did}
		db := &struct {
			*onceDB
			refresher
		}{once, refresher{&aNewCopy{fakeDB: once.fakeDB, at: newCopyAddress, asks: true}}}
		env := orderFixtureWith(t, db, builtManifest)
		(&guardFixture{o: env.o}).productionIs(production)
		env.o.opts.Manifest.Database.Golden = &schema.Golden{MaxAge: "1h"}
		p, err := env.o.provenanceOf()
		require.NoError(t, err)
		once.goldens = []provider.GoldenVersion{{ID: "gv_20260101000000_00000001", Verified: true, Provenance: p.digest(), Attestation: "{}", CreatedAt: time.Now().Add(-48 * time.Hour)}}
		_, err = db.Branch(t.Context(), "gv_20260101000000_00000001", env.o.envID)
		require.NoError(t, err)
		said := &guardLog{}
		env.o.progress = said.add

		result, err := env.o.Up(t.Context())
		requireNotDeleted(t, &did)
		require.Len(t, once.branches, 1, "the app copy that was up")
		require.NotContains(t, strings.Join(said.snapshot(), "\n"), sessionsStay)
		if ends {
			require.Equal(t, aferrors.AFDB053, codeOf(err), "%v", err)
			require.ErrorIs(t, err, provider.ErrKeepDatabase)
			require.NotContains(t, env.log.snapshot(), "runtime.up")
			require.Empty(t, env.rt.down)
			continue
		}
		require.NoError(t, err)
		require.Contains(t, env.log.snapshot(), "runtime.up")
		require.Contains(t, strings.Join(result.Degraded, "\n"), "the refresh did not finish")
	}
}

// refresher gives only the refresh of a provider.
type refresher struct{ from *aNewCopy }

func (r refresher) RefreshGolden(ctx context.Context, spec provider.GoldenSpec) (provider.GoldenVersion, error) {
	return r.from.RefreshGolden(ctx, spec)
}

// The second app copy of a comparison is only called removed when nothing of it is left.
// The runtime here cannot remove a container by its record, so one is always left.
func TestAComparisonNamesWhatItsSecondCopyLeft(t *testing.T) {
	const oracleBlock = "oracle: {base_ref: main, probes: [{name: home, path: /}]}\nload: {}\n"
	for name, compare := range map[string]func(*Orchestrator, func(string)) ([]Leftover, bool, error){
		"af oracle": func(o *Orchestrator, _ func(string)) ([]Leftover, bool, error) {
			got, err := o.Oracle(t.Context(), OracleOptions{})
			if got == nil {
				return nil, false, err
			}
			return got.Leftover, got.BaselineTornDown, err
		},
		"af load compare": func(o *Orchestrator, say func(string)) ([]Leftover, bool, error) {
			got, err := o.LoadCompare(t.Context(), LoadCompareOptions{BaseRef: "main", Duration: time.Second, Progress: say})
			if got == nil {
				return nil, false, err
			}
			return got.Leftover, got.BaselineTornDown, err
		},
	} {
		t.Run(name, func(t *testing.T) {
			isolateGuardRegistry(t)
			db := &onceDB{fakeDB: newFakeDB("acmedb"), did: &[]string{}}
			env := orderFixtureWith(t, db, registeredManifest+oracleBlock)
			repo := checkout{t: t, root: env.o.opts.Root}
			repo.git("init", "-q", "-b", "main")
			repo.commit()
			repo.git("checkout", "-qb", "feature")
			repo.write("two.txt", "two\n")
			repo.commit()
			id, err := env.o.GoldenIdentity()
			require.NoError(t, err)
			db.goldens = []provider.GoldenVersion{{ID: "gv_test", Provenance: id, Verified: true, CreatedAt: time.Now()}}
			said := &guardLog{}
			env.o.progress = said.add

			left, gone, err := compare(env.o, said.add)
			require.Len(t, env.rt.ups, 2, "both versions came up: %v", err)
			base := env.rt.ups[1].EnvID
			require.Contains(t, env.rt.down, base)
			require.False(t, gone, "it was called removed")
			require.Len(t, left, 1)
			require.Contains(t, left[0].Line, base)
			lines := strings.Join(said.snapshot(), "\n")
			require.Contains(t, lines, "was not wholly removed: "+left[0].Line)
			require.NotContains(t, lines, "is torn down")
		})
	}

	// One of which nothing is left.
	env := orderFixtureWith(t, newFakeDB("acmedb"), registeredManifest)
	said := &guardLog{}
	require.Empty(t, removeBase(t.Context(), env.o, "the baseline", baselineSuffix, said.add))
	require.Contains(t, strings.Join(said.snapshot(), "\n"), "the baseline is torn down")
}
