package env

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/events"
	"github.com/antifailure/antifailure/engine/internal/journal"
	"github.com/antifailure/antifailure/engine/internal/state"
	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// madeUnder is the copy that a checkout made under a given name.
func madeUnder(o *Orchestrator, id string, owned bool) []fakes.Held {
	return environmentOf(&Orchestrator{opts: o.opts, envID: id}, owned)
}

func namesOf(held ...[]fakes.Held) []string {
	out := []string{}
	for _, some := range held {
		for _, h := range some {
			out = append(out, h.Name)
		}
	}
	return out
}

// startedAt is a checkout that has started a copy before, so that others can find it.
func startedAt(t *testing.T, root string) *Orchestrator {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(root, StateDir), 0o700))
	o := checkoutAt(t, root)
	require.NoError(t, o.recordScope())
	require.NoError(t, o.recordEnvOwner(t.Context()))
	return o
}

// Each row is one order in which copies under the old and the new name can have come.
// removed and left are the copies that are gone and that stand after the command.
func TestDownByWhoMadeWhatStands(t *testing.T) {
	old := EnvID("shop", "main")
	type checkouts struct{ ours, theirs, gone *Orchestrator }
	for name, c := range map[string]struct {
		stands func(checkouts) (removed, left [][]fakes.Held)
		take   bool
		says   aferrors.Code
	}{
		"old name, ours": {stands: func(c checkouts) (_, _ [][]fakes.Held) {
			return [][]fakes.Held{madeUnder(c.ours, old, true)}, nil
		}},
		"old name and new name, both ours": {stands: func(c checkouts) (_, _ [][]fakes.Held) {
			return [][]fakes.Held{madeUnder(c.ours, old, true), environmentOf(c.ours, true)}, nil
		}},
		"old name, nobody's": {says: aferrors.AFRUN058, stands: func(c checkouts) (_, _ [][]fakes.Held) {
			return nil, [][]fakes.Held{madeUnder(c.ours, old, false)}
		}},
		"old name, nobody's, take over": {take: true, stands: func(c checkouts) (_, _ [][]fakes.Held) {
			return [][]fakes.Held{madeUnder(c.ours, old, false)}, nil
		}},
		"old name, its checkout is gone": {says: aferrors.AFRUN058, stands: func(c checkouts) (_, _ [][]fakes.Held) {
			return nil, [][]fakes.Held{madeUnder(c.gone, old, true)}
		}},
		"old name, its checkout is gone, take over": {take: true, stands: func(c checkouts) (_, _ [][]fakes.Held) {
			return [][]fakes.Held{madeUnder(c.gone, old, true)}, nil
		}},
		"new name ours, old name nobody's": {says: aferrors.AFRUN058, stands: func(c checkouts) (_, _ [][]fakes.Held) {
			return [][]fakes.Held{environmentOf(c.ours, true)}, [][]fakes.Held{madeUnder(c.ours, old, false)}
		}},
		"new name ours, old name nobody's, take over": {take: true, stands: func(c checkouts) (_, _ [][]fakes.Held) {
			return [][]fakes.Held{environmentOf(c.ours, true), madeUnder(c.ours, old, false)}, nil
		}},
		"new name ours, old name another checkout's": {stands: func(c checkouts) (_, _ [][]fakes.Held) {
			return [][]fakes.Held{environmentOf(c.ours, true)}, [][]fakes.Held{madeUnder(c.theirs, old, true)}
		}},
		"new name ours, old name another checkout's, take over": {take: true, stands: func(c checkouts) (_, _ [][]fakes.Held) {
			return [][]fakes.Held{environmentOf(c.ours, true)}, [][]fakes.Held{madeUnder(c.theirs, old, true)}
		}},
		"two checkouts with a new name, take over": {take: true, stands: func(c checkouts) (_, _ [][]fakes.Held) {
			return [][]fakes.Held{environmentOf(c.ours, true)}, [][]fakes.Held{environmentOf(c.theirs, true)}
		}},
		"only another checkout's, take over": {take: true, stands: func(c checkouts) (_, _ [][]fakes.Held) {
			return nil, [][]fakes.Held{environmentOf(c.theirs, true), madeUnder(c.theirs, old, true)}
		}},
		"old name, ours with a database of another checkout, take over": {take: true, says: aferrors.AFRUN057,
			stands: func(c checkouts) (_, _ [][]fakes.Held) {
				mixed := madeUnder(c.ours, old, true)
				c.theirs.Owner().Mark(mixed[1].Labels)
				return nil, [][]fakes.Held{mixed}
			}},
	} {
		t.Run(name, func(t *testing.T) {
			isolatedOwners(t)
			who := checkouts{startedAt(t, t.TempDir()), startedAt(t, t.TempDir()), startedAt(t, t.TempDir())}
			require.NoError(t, os.RemoveAll(who.gone.opts.Root))
			removed, left := c.stands(who)
			var all []fakes.Held
			for _, held := range append(append([][]fakes.Held{}, removed...), left...) {
				all = append(all, held...)
			}
			d := daemonWith(t, all...)
			// The next command, which has to find the name again.
			opts := who.ours.opts
			opts.TakeOver = c.take
			o, err := New(opts)
			require.NoError(t, err)
			if slices.Contains(d.Names(), "web-"+who.ours.envID) {
				require.Equal(t, who.ours.envID, o.EnvID(), "what runs here comes before what somebody left")
			}
			td, err := o.Down(t.Context())
			require.NoError(t, err)
			require.ElementsMatch(t, namesOf(left...), d.Names())
			if c.says == "" {
				require.Empty(t, td.Pending)
				return
			}
			require.Len(t, td.Pending, 1)
			about := "that made the environment " + old
			if c.says == aferrors.AFRUN057 {
				about = who.theirs.opts.Root
			}
			require.Contains(t, td.Pending[0].Reason, about)
			require.Equal(t, c.says == aferrors.AFRUN058, strings.Contains(td.Pending[0].Reason, "af down --take-over"))
		})
	}
}

func TestUpIsRefusedWhileNobodyCanBeFoundForTheOldCopy(t *testing.T) {
	isolatedOwners(t)
	o := startedAt(t, t.TempDir())
	d := daemonWith(t, madeUnder(o, EnvID("shop", "main"), false)...)
	_, err := checkoutAt(t, o.opts.Root).Up(t.Context())
	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFRUN058))
	require.Empty(t, d.Changes())

	// Another checkout's is no reason to refuse: that is what the new name is for.
	theirs := startedAt(t, t.TempDir())
	daemonWith(t, madeUnder(theirs, EnvID("shop", "main"), true)...)
	_, err = checkoutAt(t, o.opts.Root).Up(t.Context())
	require.NotErrorIs(t, err, aferrors.Coded(aferrors.AFRUN057))
	require.NotErrorIs(t, err, aferrors.Coded(aferrors.AFRUN058))
}

func TestACheckoutThatWasMovedFindsItsCopy(t *testing.T) {
	isolatedOwners(t)
	before := filepath.Join(t.TempDir(), "before")
	require.NoError(t, os.MkdirAll(before, 0o755))
	o := startedAt(t, before)
	stands := environmentOf(o, true)
	copied, after := filepath.Join(t.TempDir(), "copied"), filepath.Join(t.TempDir(), "after")
	require.NoError(t, os.CopyFS(copied, os.DirFS(before)))

	// A copied folder has the same file, and the first one is still there.
	d := daemonWith(t, stands...)
	takes := checkoutAt(t, copied)
	require.Equal(t, LocalEnvID(copied, "shop", "main"), takes.envID)
	takes.opts.TakeOver = true
	td, err := takes.Down(t.Context())
	require.NoError(t, err)
	require.Empty(t, td.Pending)
	require.Empty(t, d.Changes(), "a copied folder does not remove what the first one made")

	require.NoError(t, os.Rename(before, after))
	moved := checkoutAt(t, after)
	require.Equal(t, o.envID, moved.envID)
	_, err = moved.Up(t.Context())
	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFRUN058))
	td, err = moved.Down(t.Context())
	require.NoError(t, err)
	require.Len(t, td.Pending, 1)
	require.Contains(t, td.Pending[0].Reason, "that checkout was moved or deleted")
	require.Empty(t, d.Changes())

	// Another branch of the folder keeps its copy.
	opts := moved.opts
	opts.Branch, opts.TakeOver = "main-2", true
	other, err := New(opts)
	require.NoError(t, err)
	_, err = other.Down(t.Context())
	require.NoError(t, err)
	require.Empty(t, d.Changes())

	opts.Branch = "main"
	taken, err := New(opts)
	require.NoError(t, err)
	td, err = taken.Down(t.Context())
	require.NoError(t, err)
	require.Empty(t, td.Pending)
	require.Empty(t, d.Names())
	require.Equal(t, LocalEnvID(after, "shop", "main"), checkoutAt(t, after).envID, "the next copy has the name of this folder")
}

func TestAStartWritesDownTheFolderBeforeItMakesAnything(t *testing.T) {
	isolatedOwners(t)
	o := checkoutAt(t, t.TempDir())
	_, err := o.Up(t.Context())
	require.Error(t, err, "this daemon creates nothing")
	path := filepath.Join(o.opts.Root, StateDir, scopesFile)
	scope := dockerutil.ProjectScope(o.opts.Root)
	require.Equal(t, []string{scope}, readScopes(path))
	require.NoError(t, o.recordScope())
	written, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, scope+"\n", string(written), "once")
	require.NoError(t, os.WriteFile(path, []byte("../../x\n"+scope+"\n0123456789abcdef\n"), 0o600))
	require.Equal(t, []string{"0123456789abcdef"}, o.opts.earlierScopes(t.Context()))
}

// What a hosted provider has is only in the log, and Docker shows nothing of it.
func TestDownReadsTheLogOfTheOldName(t *testing.T) {
	isolatedOwners(t)
	o, old := startedAt(t, t.TempDir()), EnvID("shop", "main")
	pending := func() int {
		db, err := state.Open(t.Context(), filepath.Join(o.opts.Root, StateDir))
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		left, err := journal.New(db, clock.New(), nil).Pending(t.Context(), old)
		require.NoError(t, err)
		return len(left)
	}
	db, err := state.Open(t.Context(), filepath.Join(o.opts.Root, StateDir))
	require.NoError(t, err)
	_, err = journal.New(db, clock.New(), nil).Intent(t.Context(), old, "elsewhere", journal.KindDatabaseBranch, old, nil)
	require.NoError(t, err)
	require.NoError(t, db.Close())
	require.Equal(t, 1, pending())

	td, err := checkoutAt(t, o.opts.Root).Down(t.Context())
	require.NoError(t, err)
	require.NotEmpty(t, td.Pending, "a database that is still in the log is not reported as gone")
	require.Equal(t, 1, pending())

	// Another checkout has the name now, so the log is that of a folder this was copied from.
	daemonWith(t, madeUnder(startedAt(t, t.TempDir()), old, true)...)
	td, err = checkoutAt(t, o.opts.Root).Down(t.Context())
	require.NoError(t, err)
	require.Empty(t, td.Pending)
}

// slowDaemon waits before each list, and not before the ping.
func slowDaemon(t *testing.T, d *fakes.Daemon, wait time.Duration) {
	t.Helper()
	to, err := url.Parse(d.URL)
	require.NoError(t, err)
	proxy := httputil.NewSingleHostReverseProxy(to)
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "_ping") {
			time.Sleep(wait)
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(front.Close)
	t.Setenv("DOCKER_HOST", "tcp"+front.URL[len("http"):])
}

func TestADaemonThatIsSlowOrSilentDoesNotChangeTheName(t *testing.T) {
	isolatedOwners(t)
	ping, lists := namePing, nameLists
	t.Cleanup(func() { namePing, nameLists = ping, lists })
	o, old := startedAt(t, t.TempDir()), EnvID("shop", "main")
	stands := madeUnder(o, old, true)

	// Slower than the ping may be, and healthy.
	namePing = 200 * time.Millisecond
	d := daemonWith(t, stands...)
	slowDaemon(t, d, 300*time.Millisecond)
	require.Equal(t, old, checkoutAt(t, o.opts.Root).envID)

	// Too slow for a list: nothing is started, removed or reported under a guess.
	nameLists = 50 * time.Millisecond
	unsure := checkoutAt(t, o.opts.Root)
	require.Error(t, unsure.unnamed())
	_, err := unsure.Status(t.Context())
	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFRUN002))
	_, err = unsure.up(t.Context(), true, nil)
	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFRUN002), "not ErrNotUp")
	_, err = unsure.Up(t.Context())
	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFRUN002))
	sink := events.NewMemorySink(64)
	unsure.sinks = []events.Sink{sink}
	td, err := unsure.Down(t.Context())
	require.NoError(t, err)
	require.Empty(t, sink.OfType(events.EnvDestroyed), "nobody is told that it is gone")
	require.NotEmpty(t, td.Pending)
	require.Contains(t, td.Pending[len(td.Pending)-1].Reason, "did not answer")
	require.Empty(t, d.Changes())
	require.Equal(t, namesOf(stands), d.Names())

	// The same command finds the copy when Docker answers by then.
	nameLists = 30 * time.Second
	unsure.sinks = nil
	td, err = unsure.Down(t.Context())
	require.NoError(t, err)
	require.Empty(t, td.Pending)
	require.Equal(t, old, td.EnvID)
	require.Empty(t, d.Names())
}

// A database that its provider does not find by name has the label all the same.
func TestDownDoesNotEndWellWhileADatabaseStands(t *testing.T) {
	isolatedOwners(t)
	o, theirs := startedAt(t, t.TempDir()), startedAt(t, t.TempDir())
	for _, id := range []string{o.envID, EnvID("shop", "main")} {
		held := madeUnder(o, id, true)
		held[1].Name = "renamed-" + id
		d := daemonWith(t, append(held, environmentOf(theirs, true)...)...)
		td, err := checkoutAt(t, o.opts.Root).Down(t.Context())
		require.NoError(t, err)
		require.Contains(t, d.Names(), "renamed-"+id)
		require.Len(t, td.Pending, 1)
		require.Contains(t, td.Pending[0].Reason, "renamed-"+id)
	}
	// Also when the copy under the other name is the one with such a database.
	old := madeUnder(o, EnvID("shop", "main"), true)
	old[1].Name = "renamed"
	daemonWith(t, append(environmentOf(o, true), old...)...)
	td, err := checkoutAt(t, o.opts.Root).Down(t.Context())
	require.NoError(t, err)
	require.Len(t, td.Pending, 1)
	require.Contains(t, td.Pending[0].Reason, "renamed")
}

// Docker answers the removal of the first copy, and then no more.
func TestDownSaysSoWhenItCannotAskForTheOtherCopies(t *testing.T) {
	isolatedOwners(t)
	o := startedAt(t, t.TempDir())
	td := &Teardown{EnvID: o.envID}
	d := daemonWith(t, madeUnder(o, EnvID("shop", "main"), false)...)
	d.CutAfter(0)
	o.downEarlier(t.Context(), td)
	require.Len(t, td.Pending, 1)
	require.Contains(t, td.Pending[0].Reason, "Start Docker, then run: af down --branch main")
	o.downEarlier(t.Context(), td)
	require.Len(t, td.Pending, 1, "once")
}

func TestEveryCISystemAndEveryClusterUsesTheSharedName(t *testing.T) {
	isolatedOwners(t)
	shared := EnvID("shop", "main")
	for name, c := range map[string]struct {
		vars  map[string]string
		local bool
	}{
		"GitHub Actions":                        {vars: map[string]string{"GITHUB_ACTIONS": "true"}},
		"GitLab CI":                             {vars: map[string]string{"GITLAB_CI": "true"}},
		"Bitbucket Pipelines":                   {vars: map[string]string{"BITBUCKET_BUILD_NUMBER": "7"}},
		"Azure Pipelines":                       {vars: map[string]string{"TF_BUILD": "True"}},
		"Jenkins":                               {vars: map[string]string{"JENKINS_URL": "https://ci.example.com"}},
		"Jenkins without an address":            {vars: map[string]string{"JENKINS_HOME": "/var/jenkins", "CHANGE_ID": "7"}},
		"Buildkite":                             {vars: map[string]string{"BUILDKITE": "true"}},
		"another system":                        {vars: map[string]string{"CI": "true"}},
		"a workstation":                         {local: true},
		"a workstation with CI off":             {vars: map[string]string{"CI": "false"}, local: true},
		"a workstation that names a repository": {vars: map[string]string{"GITHUB_REPOSITORY": "acme/shop"}, local: true},
	} {
		t.Run(name, func(t *testing.T) {
			opts := checkoutAt(t, t.TempDir()).opts
			opts.Getenv = func(k string) string { return c.vars[k] }
			require.Equal(t, c.local, opts.EnvironmentID() != shared)
		})
	}
	opts := checkoutAt(t, t.TempDir()).opts
	opts.Manifest.Runtime = &schema.Runtime{Provider: schema.RuntimeKubernetes}
	require.Equal(t, shared, opts.EnvironmentID())
}

// A job finds what a shell on the same machine started, and the other way round.
func TestDownInAJobRemovesTheCopyOfTheSameFolder(t *testing.T) {
	isolatedOwners(t)
	o := startedAt(t, t.TempDir())
	inJob := o.opts
	inJob.Getenv = func(k string) string { return map[string]string{"CI": "true"}[k] }
	d := daemonWith(t, environmentOf(o, true)...)
	job, err := New(inJob)
	require.NoError(t, err)
	require.Equal(t, EnvID("shop", "main"), job.envID)
	td, err := job.Down(context.Background())
	require.NoError(t, err)
	require.Empty(t, td.Pending)
	require.Empty(t, d.Names())

	d = daemonWith(t, environmentOf(job, true)...)
	_, err = checkoutAt(t, o.opts.Root).Down(t.Context())
	require.NoError(t, err)
	require.Empty(t, d.Names())
}

// In the middle of a start nothing stands, and the next step is about the same copy.
func TestTheSecondStartOfACopyKeepsItsName(t *testing.T) {
	isolatedOwners(t)
	o := startedAt(t, t.TempDir())
	daemonWith(t, madeUnder(o, EnvID("shop", "main"), true)...)
	old := checkoutAt(t, o.opts.Root)
	daemonWith(t)
	again, err := old.restarted(1)
	require.NoError(t, err)
	require.Equal(t, old.envID, again.envID)
	image, err := old.withBranchImage("postgres:17")
	require.NoError(t, err)
	require.Equal(t, old.envID, image.envID)
	base, err := image.baselineOrchestrator(t.TempDir(), "", "-base")
	require.NoError(t, err)
	require.Equal(t, LocalEnvID(o.opts.Root, "shop", "main-base"), base.envID)
}
