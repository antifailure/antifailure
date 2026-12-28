package env

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/build"
	"github.com/antifailure/antifailure/engine/internal/envcert"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/extension"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// keepingRuntime holds containers the way the local runtime does: a service keeps its
// container while its image and its certificate authority are the same.
type keepingRuntime struct {
	*orderRuntime
	url     string // where every service answers, when it does
	made    int
	runs    map[string]keptService
	ca      *envcert.Authority
	crashed bool
	silent  bool
	noProxy bool
	// proxyStopped is a proxy whose container is there and does not run.
	proxyStopped    bool
	emulatorStopped bool
	// ahead is how far the clock of the machine with the containers is from this one, and
	// clockErr what it answers when it cannot say.
	ahead    time.Duration
	clockErr error
	// onStatus runs before the runtime answers what is up.
	onStatus func()
	// onInventory runs after the first answer about what is up, and before the lock.
	onInventory func()
}

type keptService struct {
	id, image, ca string
	at            time.Time
}

func (r *keepingRuntime) Up(ctx context.Context, spec provider.EnvSpec) (provider.Env, error) {
	if _, err := r.orderRuntime.Up(ctx, spec); err != nil {
		return provider.Env{}, err
	}
	for _, s := range spec.Services {
		if was := r.runs[s.Name]; was.image != s.Image || was.ca != spec.CACertPEM {
			r.made++
			r.runs[s.Name] = keptService{fmt.Sprintf("c%d", r.made), s.Image, spec.CACertPEM, time.Now().Add(r.ahead).Truncate(time.Second)}
		}
	}
	if spec.CACertPEM != "" {
		r.ca = &envcert.Authority{CertPEM: spec.CACertPEM, KeyPEM: spec.CAKeyPEM}
	}
	r.crashed = false
	out, err := r.Status(ctx, spec.EnvID)
	out.ProxyReady = true
	return out, err
}

func (r *keepingRuntime) Now(context.Context) (time.Time, error) {
	return time.Now().Add(r.ahead), r.clockErr
}

func (r *keepingRuntime) Status(_ context.Context, envID string) (provider.Env, error) {
	if r.onStatus != nil {
		r.onStatus()
	}
	// The local runtime says nothing about the proxy here, only Up does.
	out := provider.Env{EnvID: envID}
	for name, s := range r.runs {
		up := !r.crashed || name != "web"
		state := "running"
		if !up {
			state = "exited"
		}
		out.Services = append(out.Services, provider.RunningService{Name: name, Kind: "web", ContainerID: s.id, State: state, Ready: up, URL: r.url})
	}
	return out, nil
}

func (r *keepingRuntime) Inventory(context.Context) ([]provider.Resource, error) {
	if r.onInventory != nil {
		r.onInventory()
	}
	var out []provider.Resource
	if len(r.runs) > 0 && !r.noProxy {
		out = append(out, provider.Resource{ID: "proxy", Kind: "container/sidecar", EnvID: theEnv,
			Labels: map[string]string{"state": r.proxyState()}})
	}
	if r.emulatorStopped {
		out = append(out, provider.Resource{ID: "emulator", Kind: "container/emulator", EnvID: theEnv,
			Labels: map[string]string{"state": "exited"}})
	}
	for name, s := range r.runs {
		labels := map[string]string{"service": name, "state": "running"}
		if !r.silent {
			labels["image"] = s.image
		}
		out = append(out, provider.Resource{ID: s.id, Kind: "container/service", EnvID: theEnv, CreatedAt: s.at, Labels: labels})
	}
	return out, nil
}

func (r *keepingRuntime) proxyState() string {
	if r.proxyStopped {
		return "exited"
	}
	return "running"
}

func (r *keepingRuntime) Authority(context.Context, string) (*envcert.Authority, error) {
	return r.ca, nil
}

// theEnv is the branch of the fixture, set when it is made.
var theEnv string

type keepingProvider struct{ rt provider.Runtime }

func (p keepingProvider) Name() string { return "acmert" }

func (p keepingProvider) Open(context.Context, extension.RuntimeConfig) (provider.Runtime, error) {
	return p.rt, nil
}

type liveCopy struct {
	*orderEnv
	t  *testing.T
	rt *keepingRuntime
	db *ownedOrderDB
}

func newLiveCopy(t *testing.T, body string) *liveCopy {
	t.Helper()
	isolateGuardRegistry(t)
	db := &ownedOrderDB{
		orderDB:  &orderDB{fakeDB: newFakeDB("acmedb"), log: &orderLog{}},
		existing: map[string]provider.ExistingBranch{},
	}
	env := orderFixtureWith(t, db, body)
	db.log = env.log
	rt := &keepingRuntime{orderRuntime: env.rt, runs: map[string]keptService{}}
	reg := extension.NewRegistry()
	reg.AddDatabaseProvider(&anyDBProvider{name: "acmedb", db: db})
	reg.AddRuntimeProvider(keepingProvider{rt})
	env.o.opts.Extensions = reg
	theEnv = env.o.EnvID()
	c := &liveCopy{orderEnv: env, t: t, rt: rt, db: db}
	c.put(".gitignore", "out/\n.antifailure/\n")
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"},
		{"-c", "user.name=a", "-c", "user.email=a@example.invalid", "commit", "-qm", "first"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = env.o.opts.Root
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}
	return c
}

func (c *liveCopy) put(path, body string) {
	c.t.Helper()
	full := filepath.Join(c.o.opts.Root, path)
	require.NoError(c.t, os.MkdirAll(filepath.Dir(full), 0o755))
	require.NoError(c.t, os.WriteFile(full, []byte(body), 0o644))
}

func (c *liveCopy) up() {
	c.t.Helper()
	_, err := c.o.Up(context.Background())
	require.NoError(c.t, err)
}

func (c *liveCopy) refresh() *UpToDate {
	c.t.Helper()
	got, err := c.o.BringUpToDate(context.Background())
	require.NoError(c.t, err)
	return got
}

func TestBringUpToDate_StartsNothingWhereNothingIsUp(t *testing.T) {
	c := newLiveCopy(t, fourManifest)
	asked := 0
	c.rt.onStatus = func() { asked++ }
	_, err := c.o.BringUpToDate(context.Background())
	require.ErrorIs(t, err, ErrNotUp)
	require.Equal(t, 1, asked, "it does not wait for the lock to say so")
	require.Empty(t, c.log.snapshot())
	require.Empty(t, c.db.branches)
}

// af down can finish between the question what is up and the lock.
func TestBringUpToDate_SeesADownThatFinishedBeforeTheLock(t *testing.T) {
	c := newLiveCopy(t, fourManifest)
	c.up()
	c.put("web/page.js", "edited\n")
	before, asked := len(c.log.snapshot()), 0
	c.rt.onStatus = func() {
		if asked++; asked == 2 {
			c.rt.runs = map[string]keptService{}
		}
	}
	_, err := c.o.BringUpToDate(context.Background())
	require.ErrorIs(t, err, ErrNotUp)
	require.Len(t, c.log.snapshot(), before, "nothing is built or started")
}

func TestBringUpToDate_ReplacesOnlyTheServiceThatChanged(t *testing.T) {
	c := newLiveCopy(t, fourManifest)
	c.up()
	was := c.rt.runs["api"]
	same := c.refresh()
	require.Empty(t, same.Replaced)
	require.Equal(t, was.id, c.rt.runs["api"].id)
	require.Len(t, c.rt.ups, 1, "nothing changed, so there is no second start to wait for")

	c.put("web/page.js", "new\n")
	got := c.refresh()
	require.Equal(t, []string{"web"}, got.Replaced)
	require.Equal(t, was.id, c.rt.runs["api"].id, "the others keep running")
	require.Len(t, got.Copy.Containers, 4)
	require.Equal(t, []string{c.rt.runs["web"].image}, got.Copy.Images["web"])
	require.Equal(t, c.rt.runs["web"].at, got.Copy.Newest)
}

// A change that broke one service leaves the database, and the next edit mends it.
// Which golden is newest says nothing about a database that is there already.
func TestBringUpToDate_KeepsTheDatabaseWhateverStateTheServicesAreIn(t *testing.T) {
	c := newLiveCopy(t, fourManifest)
	c.up()
	branch, goldens := c.db.branches[theEnv], len(c.db.goldens)
	newer := c.db.goldens[0]
	newer.ID = "gv_20270101000000_00000009"
	c.db.goldens = append(c.db.goldens, newer)
	c.rt.crashed = true
	at := len(c.log.snapshot())
	c.put("web/page.js", "mended\n")
	require.Equal(t, []string{"web"}, c.refresh().Replaced)
	require.Equal(t, branch, c.db.branches[theEnv])
	require.NotContains(t, c.log.snapshot()[at:], "destroy")
	require.Equal(t, 1, c.db.made, "a second one would start with none of the data")
	require.Len(t, c.db.goldens, goldens+1, "production is not read again")
}

func TestBringUpToDate_RefusesTheDatabaseOfAnotherCheckout(t *testing.T) {
	c := newLiveCopy(t, fourManifest)
	c.up()
	c.put("web/page.js", "edited\n")
	ex := c.db.existing[theEnv]
	ex.HasOwner, ex.Owner.OwnerHash = true, "somebody-else"
	c.db.existing[theEnv] = ex
	starts := len(c.rt.ups)
	_, err := c.o.BringUpToDate(context.Background())
	require.Equal(t, aferrors.AFDB051, codeOf(err))
	require.Len(t, c.rt.ups, starts)
}

// fourManifest gives each service a folder of its own to be built from. With the whole
// repository as the context, every edit is an edit of every service.
const fourManifest = `
version: 1
name: four
services:
  - {name: web, kind: web, path: web, command: node server.js, port: 3000, build: {context: web}}
  - {name: site, kind: web, path: site, command: node server.js, port: 3001, build: {context: site}}
  - {name: worker, kind: worker, path: worker, command: node worker.js, build: {context: worker}}
  - {name: api, kind: web, path: api, command: node api.js, port: 3002, build: {context: api}}
database:
  provider: acmedb
runtime:
  provider: acmert
  ttl: 30m
`

// What this process remembers is not enough when anything but the code changed.
func TestBringUpToDate_StartsAgainWhenAnythingElseChanged(t *testing.T) {
	for name, change := range map[string]func(c *liveCopy){
		"a service stopped": func(c *liveCopy) { c.rt.crashed = true },
		"another process replaced one": func(c *liveCopy) {
			s := c.rt.runs["web"]
			s.id = "other"
			c.rt.runs["web"] = s
		},
		"a setting": func(c *liveCopy) { c.o.opts.Manifest.Services[0].Command = "node other.js" },
		"a secret": func(c *liveCopy) {
			c.o.opts.Secrets = secrets.NewChain(secrets.NewProvidedSource("shop", map[string]string{"SHOP_KEY": "new value"}))
		},
		"no proxy":           func(c *liveCopy) { c.rt.noProxy = true },
		"a stopped emulator": func(c *liveCopy) { c.rt.emulatorStopped = true },
		"a stopped proxy":    func(c *liveCopy) { c.rt.proxyStopped = true },
	} {
		t.Run(name, func(t *testing.T) {
			c := newLiveCopy(t, strings.Replace(fourManifest, "build: {context: web}}", "build: {context: web}, env: [{name: SHOP_KEY, required: false}]}", 1))
			c.up()
			change(c)
			c.refresh()
			require.Len(t, c.rt.ups, 2)
		})
	}
}

// Two calls wait for one lock. The second finds the new containers when it gets it.
func TestBringUpToDate_NamesOnlyWhatThisCallReplaced(t *testing.T) {
	c := newLiveCopy(t, fourManifest)
	c.up()
	c.put("web/page.js", "new\n")
	c.rt.onInventory = func() {
		c.rt.onInventory = nil
		c.up()
	}
	require.Empty(t, c.refresh().Replaced)
}

const inspectedManifest = fourManifest + `
egress:
  default: block
  rules:
    - host: api.example.com
      mode: allow
      methods: [GET]
`

// Every service trusts the environment's own authority, so a new one on every start
// replaced every service, and the sidecar with the record of what was called.
func TestUp_KeepsTheAuthorityOfTheCopyThatIsUp(t *testing.T) {
	c := newLiveCopy(t, inspectedManifest)
	c.up()
	first := c.rt.ca
	require.NotNil(t, first, "the policy inspects")
	id := c.rt.runs["api"].id
	c.up()
	require.Equal(t, first.CertPEM, c.rt.ca.CertPEM)
	require.Equal(t, id, c.rt.runs["api"].id)

	old, err := envcert.Generate(theEnv, time.Now().Add(-envcert.Lifetime))
	require.NoError(t, err)
	c.rt.ca = old
	c.up()
	require.NotEqual(t, old.CertPEM, c.rt.ca.CertPEM, "one that is about to end is replaced")
}

func TestDrifted_TellsAnEditFromAFileARunWrote(t *testing.T) {
	ctx := context.Background()
	c := newLiveCopy(t, fourManifest)
	c.up()
	then := c.refresh()

	d, err := c.o.Drifted(ctx, then)
	require.NoError(t, err)
	require.Equal(t, Drift{}, d)

	c.put("out/trace.zip", "x")
	c.put("README.md", "no service is built from this\n")
	d, err = c.o.Drifted(ctx, then)
	require.NoError(t, err)
	require.Equal(t, Drift{}, d)

	c.put("web/page.js", "new\n")
	d, err = c.o.Drifted(ctx, then)
	require.NoError(t, err)
	require.Equal(t, Drift{Edited: []string{"web"}}, d)

	c.refresh()
	d, err = c.o.Drifted(ctx, then)
	require.NoError(t, err)
	require.True(t, d.Replaced)
}

// An edit while the images are built may be in them or not, so it is one made later.
func TestDrifted_AnEditDuringTheBuildCounts(t *testing.T) {
	c := newLiveCopy(t, fourManifest)
	c.up()
	c.put("web/page.js", "edited\n")
	built := c.o.buildWith
	c.o.buildWith = func(ctx context.Context, req build.Request) (build.Result, error) {
		res, err := built(ctx, req)
		if req.Service == "web" {
			c.put("web/page.js", "during\n")
		}
		return res, err
	}
	then := c.refresh()
	d, err := c.o.Drifted(context.Background(), then)
	require.NoError(t, err)
	require.Equal(t, []string{"web"}, d.Edited)
}

func TestOlderThanCode_NamesWhatWasEditedAndChangesNothing(t *testing.T) {
	ctx := context.Background()
	c := newLiveCopy(t, fourManifest)
	c.up()
	older, err := c.o.OlderThanCode(ctx)
	require.NoError(t, err)
	require.Empty(t, older)

	at := c.log.snapshot()
	c.put("worker/job.js", "new\n")
	older, err = c.o.OlderThanCode(ctx)
	require.NoError(t, err)
	require.Equal(t, []string{"worker"}, older)
	require.Equal(t, at, c.log.snapshot(), "nothing is built or started")

	c.rt.silent = true
	_, err = c.o.OlderThanCode(ctx)
	require.ErrorContains(t, err, "does not say")
}

func TestBringUpToDate_ABuildThatFailsIsAnError(t *testing.T) {
	c := newLiveCopy(t, fourManifest)
	c.up()
	c.put("web/page.js", "edited\n")
	starts := len(c.rt.ups)
	c.o.buildWith = func(context.Context, build.Request) (build.Result, error) {
		return build.Result{}, errors.New("syntax error")
	}
	_, err := c.o.BringUpToDate(context.Background())
	require.ErrorContains(t, err, "syntax error")
	require.Len(t, c.rt.ups, starts, "what ran keeps running")
}

func TestCurrentSince(t *testing.T) {
	root := t.TempDir()
	t0 := time.Now().UTC().Truncate(time.Second)
	all := t0.Add(time.Hour)
	a := RunningCopy{Containers: []string{"a", "b"}, Oldest: t0, Now: all}
	require.True(t, CurrentSince(root, "e", a, a).IsZero(), "nobody knows when their code started")

	n := RunningCopy{Containers: []string{"c", "d"}, Oldest: all, Now: all.Add(time.Hour)}
	silent := a
	silent.Now = time.Time{}
	require.True(t, CurrentSince(root, "e", silent, n).IsZero(), "nobody knows when they were replaced")
	require.True(t, CurrentSince(root, "e", n, n).IsZero(), "and nothing was kept")
	require.True(t, all.Equal(CurrentSince(root, "e", a, n)), "all were replaced")
	require.True(t, all.Equal(CurrentSince(root, "e", n, n)), "a later call still knows it")
}

// Docker Desktop runs the containers in a virtual machine and DOCKER_HOST can name another
// computer. The proxy writes the time of a call with the clock over there.
func TestBringUpToDate_TheMomentIsOnTheClockOfTheContainers(t *testing.T) {
	for _, ahead := range []time.Duration{0, -time.Hour, time.Hour} {
		t.Run(ahead.String(), func(t *testing.T) {
			c := newLiveCopy(t, fourManifest)
			c.rt.ahead = ahead
			c.up()
			for _, service := range []string{"web", "site", "worker", "api"} {
				c.put(service+"/page.js", "new\n")
			}
			before, _ := c.rt.Now(context.Background())
			got := c.refresh()
			after, _ := c.rt.Now(context.Background())
			require.Len(t, got.Replaced, 4)
			require.False(t, got.Since.IsZero())
			require.False(t, got.Since.Before(before.Truncate(time.Second)))
			require.False(t, got.Since.After(after))
			require.False(t, got.Copy.Oldest.Before(got.Since), "what new code does while it starts is after it")
			require.True(t, got.Since.Equal(c.refresh().Since), "the next command still knows it")
		})
	}
}

func TestRunningCopy_AClockThatDoesNotAnswerIsAnError(t *testing.T) {
	c := newLiveCopy(t, fourManifest)
	c.up()
	c.rt.clockErr = errors.New("no time")
	_, err := c.o.runs(context.Background())
	require.ErrorContains(t, err, "no time")
}

func TestDecisionsSince(t *testing.T) {
	t0 := time.Now()
	ds := []local.Decision{{Host: "old", At: t0.Add(-time.Second)}, {Host: "no-time"}, {Host: "new", At: t0}}
	require.Nil(t, DecisionsSince(nil, t0))
	require.Len(t, DecisionsSince(ds, time.Time{}), 3)
	require.Equal(t, ds[1:], DecisionsSince(ds, t0))
}
