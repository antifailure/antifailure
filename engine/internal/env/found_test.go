package env

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/journal"
	"github.com/antifailure/antifailure/engine/internal/lock"
	"github.com/antifailure/antifailure/engine/pkg/extension"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// heldDB is a provider that says what it holds, as a hosted one does on any machine.
type heldDB struct {
	*ownedOrderDB
	held []provider.Resource
	err  error
}

func (d *heldDB) Inventory(context.Context) ([]provider.Resource, error) { return d.held, d.err }

func TestFind(t *testing.T) {
	mine := func(*liveCopy) []provider.Resource {
		return []provider.Resource{{Kind: "branch", ID: "br-7", EnvID: theEnv}}
	}
	for _, tc := range []struct {
		name         string
		up           bool
		crashed      bool
		held         func(*liveCopy) []provider.Resource
		onlyDatabase bool
		want         Found
	}{
		{name: "nothing", want: Found{}},
		{name: "it is up", up: true, want: Found{There: true}},
		{name: "every service is stopped", up: true, crashed: true, want: Found{There: true, Stopped: "web is exited"}},
		{name: "a database whose services are gone", held: mine, want: Found{Left: "the database br-7"}},
		{name: "the database of another branch", held: func(*liveCopy) []provider.Resource {
			return []provider.Resource{{Kind: "branch", EnvID: "somebody-else"}, {Kind: "golden"}}
		}, want: Found{}},
		{name: "only the database is asked for, and it is there", held: mine, onlyDatabase: true, want: Found{There: true}},
		{name: "only the database is asked for, and it is not there", onlyDatabase: true, want: Found{}},
		{name: "only the database is asked for, and services are up without it", up: true, crashed: true, onlyDatabase: true, want: Found{Left: "a part without its database (web is exited)"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newLiveCopy(t, fourManifest)
			db := &heldDB{ownedOrderDB: c.db}
			if tc.held != nil {
				db.held = tc.held(c)
			}
			reg := extension.NewRegistry()
			reg.AddDatabaseProvider(&anyDBProvider{name: "acmedb", db: db})
			reg.AddRuntimeProvider(keepingProvider{c.rt})
			c.o.opts.Extensions = reg
			if tc.up {
				c.up()
			}
			if tc.crashed {
				for name := range c.rt.runs {
					if name != "web" {
						delete(c.rt.runs, name)
					}
				}
				c.rt.crashed = true
			}
			before := len(c.log.snapshot())
			got, err := c.o.Find(context.Background(), tc.onlyDatabase)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
			require.Len(t, c.log.snapshot(), before, "looking changed something")
		})
	}
}

// threeLooks is a clock on which only a wait takes time, and each one half of
// startWait. So the third look is the last, however slow the machine is.
type threeLooks struct{ *clock.Fake }

func (c threeLooks) After(time.Duration) <-chan time.Time {
	c.Advance(startWait / 2)
	return c.Fake.After(0)
}

func (c *liveCopy) endsAfterThreeLooks() {
	c.o.opts.Clock = threeLooks{clock.NewFake(time.Now())}
}

// Docker calls a container running before the program in it listens.
func TestFind_AsksTheServiceThatARunOpens(t *testing.T) {
	serve := func(h http.HandlerFunc) string {
		s := httptest.NewServer(h)
		t.Cleanup(s.Close)
		return s.URL
	}
	closed := httptest.NewServer(nil)
	closed.Close()
	drop := func(w http.ResponseWriter, _ *http.Request) {
		if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
			_ = conn.Close()
		}
	}
	var asked atomic.Int32
	starting := func(w http.ResponseWriter, r *http.Request) {
		if asked.Add(1) < 4 {
			drop(w, r)
		}
	}
	for name, tc := range map[string]struct {
		url  string
		want bool
	}{
		"nothing listens":                  {closed.URL, true},
		"the connection is dropped":        {serve(drop), true},
		"it answers a moment later":        {serve(starting), false},
		"it answers":                       {serve(func(http.ResponseWriter, *http.Request) {}), false},
		"it answers with an error":         {serve(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }), false},
		"it is slow":                       {serve(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }), false},
		"it is an address of a cluster":    {strings.Replace(closed.URL, "127.0.0.1", "localhost", 1), false},
		"the environment opens no address": {"", false},
	} {
		t.Run(name, func(t *testing.T) {
			c := newLiveCopy(t, fourManifest)
			c.up()
			if tc.want {
				c.endsAfterThreeLooks()
			}
			c.rt.url = tc.url
			got, err := c.o.Find(context.Background(), false)
			require.NoError(t, err)
			want := Found{There: true}
			if tc.want {
				want.Stopped = "web does not answer"
			}
			require.Equal(t, want, got)
		})
	}
}

// The numbers are the ones Windows gives, so this holds on every system.
func TestHungUp(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"reset":              {syscall.ECONNRESET, true},
		"refused":            {syscall.ECONNREFUSED, true},
		"reset on Windows":   {syscall.Errno(10054), true},
		"refused on Windows": {syscall.Errno(10061), true},
		"closed":             {io.EOF, true},
		"slow":               {context.DeadlineExceeded, false},
		"it answers":         {nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			err := tc.err
			if err != nil {
				err = &net.OpError{Op: "dial", Err: os.NewSyscallError("connectex", err)}
			}
			require.Equal(t, tc.want, hungUp(err))
		})
	}
}

// af up asks the health path of a service, so a service may drop everything else.
func TestFind_AsksTheHealthPath(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
				_ = conn.Close()
			}
		}
	}))
	t.Cleanup(s.Close)
	for path, want := range map[string]Found{
		"/healthz": {There: true},
		"/":        {There: true, Stopped: "web does not answer"},
	} {
		t.Run(path, func(t *testing.T) {
			c := newLiveCopy(t, strings.Replace(fourManifest, "port: 3000", "port: 3000, health_path: "+path, 1))
			c.up()
			c.rt.url = s.URL
			looks := 1
			if want.Stopped != "" {
				c.endsAfterThreeLooks()
				looks = 3
			}
			asked := 0
			c.rt.onStatus = func() { asked++ }
			got, err := c.o.Find(context.Background(), false)
			require.NoError(t, err)
			require.Equal(t, want, got)
			require.Equal(t, looks, asked, "it waits only for what is not ready")
		})
	}
}

// The services of an environment start one after another, so a worker or an api can be
// up before the service that a run opens has a container.
func TestFind_WaitsForAServiceThatIsNotThereYet(t *testing.T) {
	answers := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(answers.Close)
	optional := strings.Replace(fourManifest, "port: 3001", "port: 3001, optional: true", 1)
	worker := regexp.MustCompile(`kind: web,|port: \d+, `).ReplaceAllStringFunc(fourManifest, func(m string) string {
		if strings.HasPrefix(m, "port") {
			return ""
		}
		return "kind: worker,"
	})
	late := Found{There: true, Stopped: "web is not started yet"}
	for name, tc := range map[string]struct {
		manifest string
		gone     []string
		comes    bool // web gets its container while the run waits
		ends     bool // the environment is removed while the run waits
		once     bool // there is nothing to wait for
		want     Found
	}{
		"only web is missing":                      {gone: []string{"web"}, want: late},
		"only the worker is there":                 {gone: []string{"web", "site", "api"}, want: late},
		"it comes a moment later":                  {gone: []string{"web"}, comes: true, want: Found{There: true}},
		"the environment goes away":                {gone: []string{"web"}, ends: true, want: Found{}},
		"the project has nothing to open":          {manifest: worker, gone: []string{"web"}, once: true, want: Found{There: true}},
		"another service is optional and left out": {manifest: optional, gone: []string{"site"}, once: true, want: Found{There: true}},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.manifest == "" {
				tc.manifest = fourManifest
			}
			c := newLiveCopy(t, tc.manifest)
			c.up()
			c.endsAfterThreeLooks()
			c.rt.url = answers.URL
			web := c.rt.runs["web"]
			for _, n := range tc.gone {
				delete(c.rt.runs, n)
			}
			asked := 0
			c.rt.onStatus = func() {
				if asked++; asked < 3 {
					return
				}
				if tc.comes {
					c.rt.runs["web"] = web
				}
				if tc.ends {
					c.rt.runs = map[string]keptService{}
				}
			}
			got, err := c.o.Find(context.Background(), false)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
			if tc.once {
				require.Equal(t, 1, asked, "it does not wait")
			} else {
				require.Equal(t, 3, asked, "it looks again")
			}
		})
	}
}

func TestFind_StopsWaitingWhenTheRunIsStopped(t *testing.T) {
	c := newLiveCopy(t, fourManifest)
	c.up()
	delete(c.rt.runs, "web")
	ctx, stop := context.WithCancel(context.Background())
	c.rt.onStatus = stop
	_, err := c.o.Find(ctx, false)
	require.ErrorIs(t, err, context.Canceled)
}

func TestFind_SaysWhenItCannotLook(t *testing.T) {
	c := newLiveCopy(t, fourManifest)
	reg := extension.NewRegistry()
	reg.AddDatabaseProvider(&anyDBProvider{name: "acmedb", db: &heldDB{ownedOrderDB: c.db, err: errors.New("no answer")}})
	reg.AddRuntimeProvider(keepingProvider{c.rt})
	c.o.opts.Extensions = reg
	_, err := c.o.Find(context.Background(), false)
	require.ErrorContains(t, err, "no answer")
}

// startingRuntime can fail a start, and really removes on Down.
type startingRuntime struct {
	*keepingRuntime
	upErr error
	// late fails the start after the containers are there.
	late bool
}

func (r *startingRuntime) Up(ctx context.Context, spec provider.EnvSpec) (provider.Env, error) {
	if r.upErr != nil && !r.late {
		return provider.Env{}, r.upErr
	}
	for _, service := range spec.Services {
		if err := spec.Journal("container", service.Name); err != nil {
			return provider.Env{}, err
		}
	}
	out, err := r.keepingRuntime.Up(ctx, spec)
	if err == nil {
		err = r.upErr
	}
	return out, err
}

func (r *startingRuntime) Down(ctx context.Context, envID string) (provider.Teardown, error) {
	r.runs = map[string]keptService{}
	return r.keepingRuntime.Down(ctx, envID)
}

type startingCopy struct {
	*liveCopy
	run *startingRuntime
}

func newStartingCopy(t *testing.T, body string) *startingCopy {
	t.Helper()
	c := newLiveCopy(t, body)
	rt := &startingRuntime{keepingRuntime: c.rt}
	reg := extension.NewRegistry()
	reg.AddDatabaseProvider(&anyDBProvider{name: "acmedb", db: c.db})
	reg.AddRuntimeProvider(keepingProvider{rt})
	c.o.opts.Extensions = reg
	return &startingCopy{c, rt}
}

// end is what a run does when it is over.
func (c *startingCopy) end(mine bool) {
	c.t.Helper()
	if mine {
		_, err := c.o.Down(context.Background())
		require.NoError(c.t, err)
	}
}

func (c *startingCopy) stands() {
	c.t.Helper()
	require.Len(c.t, c.rt.runs, 4, "the services")
	require.Contains(c.t, c.db.branches, theEnv, "the database")
}

func (c *startingCopy) gone() {
	c.t.Helper()
	require.Empty(c.t, c.rt.runs, "the services")
	require.NotContains(c.t, c.db.branches, theEnv, "the database")
}

func TestUpIfNone_NoneThenOursAlone(t *testing.T) {
	c := newStartingCopy(t, fourManifest)
	found, mine, err := c.o.UpIfNone(context.Background(), false)
	require.NoError(t, err)
	require.Equal(t, Found{}, found)
	require.True(t, mine)
	c.stands()
	c.end(mine)
	c.gone()
}

// The answer "none" is old by the time the lock is ours.
func TestUpIfNone_SomebodyStartsBetweenTheLookAndTheLock(t *testing.T) {
	c := newStartingCopy(t, fourManifest)
	found, err := c.o.Find(context.Background(), false)
	require.NoError(t, err)
	require.Equal(t, Found{}, found)
	c.up()
	found, mine, err := c.o.UpIfNone(context.Background(), false)
	require.NoError(t, err)
	require.True(t, found.There)
	require.Len(t, c.rt.ups, 1, "it is not started a second time")
	c.end(mine)
	c.stands()
}

func TestUpIfNone_RefusedByTheLock(t *testing.T) {
	c := newStartingCopy(t, fourManifest)
	c.up()
	held, err := lock.Acquire(filepath.Join(c.o.opts.Root, StateDir, theEnv+".lock"), clock.New(), "af up")
	require.NoError(t, err)
	_, mine, err := c.o.UpIfNone(context.Background(), false)
	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFRUN003))
	require.NoError(t, held.Release())
	c.end(mine)
	c.stands()
}

// Another machine on the same cluster has made its database, and its services come
// up while this start is refused.
func TestUpIfNone_RefusedByTheDatabase(t *testing.T) {
	c := newStartingCopy(t, fourManifest)
	c.up()
	ex := c.db.existing[theEnv]
	ex.HasOwner, ex.Owner.OwnerHash = true, "somebody-else"
	c.db.existing[theEnv] = ex
	theirs := c.rt.runs
	c.rt.runs = map[string]keptService{}
	_, mine, err := c.o.UpIfNone(context.Background(), false)
	require.Equal(t, aferrors.AFDB051, codeOf(err))
	c.rt.runs = theirs
	c.end(mine)
	c.stands()
}

// racedDB is a database that another folder took a moment earlier.
type racedDB struct{ *ownedOrderDB }

func (racedDB) Branch(context.Context, string, string) (provider.Branch, error) {
	return provider.Branch{}, aferrors.Coded(aferrors.AFDB051, "checkout", "another checkout", "expiry", "unknown")
}

// Another folder can take the database after this one has written down that it is
// going to make it.
func TestUpIfNone_LosesTheRaceForTheDatabase(t *testing.T) {
	for name, had := range map[string]bool{"in a folder that is new": false, "with old records": true} {
		t.Run(name, func(t *testing.T) { losesTheRace(t, had) })
	}
}

func losesTheRace(t *testing.T, had bool) {
	c := newStartingCopy(t, fourManifest)
	if had {
		c.up()
		c.rt.runs = map[string]keptService{}
		c.db.existing = map[string]provider.ExistingBranch{}
		time.Sleep(5 * time.Millisecond)
	}
	reg := extension.NewRegistry()
	reg.AddDatabaseProvider(&anyDBProvider{name: "acmedb", db: racedDB{c.db}})
	reg.AddRuntimeProvider(keepingProvider{c.run})
	c.o.opts.Extensions = reg
	_, mine, err := c.o.UpIfNone(context.Background(), false)
	require.Equal(t, aferrors.AFDB051, codeOf(err))
	require.False(t, mine)
}

// halfDB begins a database, and its answer is lost or says that there is none.
type halfDB struct {
	*ownedOrderDB
	err error
}

func (d halfDB) Branch(ctx context.Context, version, id string) (provider.Branch, error) {
	if refusedBeforeMaking(d.err) {
		return provider.Branch{}, d.err
	}
	if _, err := d.ownedOrderDB.Branch(ctx, version, id); err != nil {
		return provider.Branch{}, err
	}
	return provider.Branch{}, d.err
}

// A hosted provider can take the request and its answer can get lost. An older open
// record must not hide that this start made the database, and must not make a refused
// start look like one that did.
func TestUpIfNone_LosesTheAnswerAboutTheDatabase(t *testing.T) {
	refused := aferrors.Coded(aferrors.AFDB051, "checkout", "another checkout", "expiry", "unknown")
	for name, tc := range map[string]struct {
		old  bool
		err  error
		mine bool
	}{
		"stopped, no record":              {false, context.Canceled, true},
		"stopped, an old open record":     {true, context.Canceled, true},
		"no answer, an old open record":   {true, errors.New("connection reset"), true},
		"refused, no record":              {false, refused, false},
		"refused, an old open record":     {true, refused, false},
		"never asked, an old open record": {true, &provider.NotAskedError{Err: context.DeadlineExceeded}, false},
	} {
		t.Run(name, func(t *testing.T) {
			c := newStartingCopy(t, fourManifest)
			reg := extension.NewRegistry()
			reg.AddDatabaseProvider(&anyDBProvider{name: "acmedb", db: halfDB{c.db, tc.err}})
			reg.AddRuntimeProvider(keepingProvider{c.run})
			c.o.opts.Extensions = reg
			if tc.old {
				s, err := c.o.open(context.Background(), "af up")
				require.NoError(t, err)
				_, err = s.journal.Intent(context.Background(), theEnv, "acmedb", journal.KindDatabaseBranch, theEnv, nil)
				require.NoError(t, err)
				s.close()
				time.Sleep(5 * time.Millisecond)
			}
			_, mine, err := c.o.UpIfNone(context.Background(), false)
			require.ErrorIs(t, err, tc.err)
			require.Equal(t, tc.mine, mine)
			c.end(mine)
			c.gone()
		})
	}
}

func TestUpIfNone_FailsBeforeItMadeAnything(t *testing.T) {
	c := newStartingCopy(t, strings.Replace(fourManifest, "build: {context: web}}",
		"build: {context: web}, env: [{name: SHOP_KEY, required: true}]}", 1))
	_, mine, err := c.o.UpIfNone(context.Background(), false)
	require.ErrorContains(t, err, "SHOP_KEY")
	require.False(t, mine)
}

func TestUpIfNone_FailsHalfWay(t *testing.T) {
	for name, late := range map[string]bool{"before the first container": false, "after the first container": true} {
		t.Run(name, func(t *testing.T) {
			c := newStartingCopy(t, fourManifest)
			c.run.upErr, c.run.late = errors.New("web did not start"), late
			_, mine, err := c.o.UpIfNone(context.Background(), false)
			require.ErrorContains(t, err, "web did not start")
			require.Contains(t, c.db.branches, theEnv, "there is something to remove")
			require.Equal(t, late, len(c.rt.runs) > 0)
			c.end(mine)
			c.gone()
		})
	}
}

// Bringing a copy up to date keeps its database, so the start asks for none. The
// containers that it made count.
func TestUp_MakesOnlyContainers(t *testing.T) {
	c := newLiveCopy(t, fourManifest)
	c.up()
	made := c.db.made
	reg := extension.NewRegistry()
	reg.AddDatabaseProvider(&anyDBProvider{name: "acmedb", db: c.db})
	reg.AddRuntimeProvider(keepingProvider{&startingRuntime{keepingRuntime: c.rt, upErr: errors.New("web did not start"), late: true}})
	c.o.opts.Extensions = reg
	c.put("web/page.js", "edited\n")
	time.Sleep(5 * time.Millisecond)
	got, err := c.o.up(context.Background(), true, nil)
	require.ErrorContains(t, err, "web did not start")
	require.Equal(t, made, c.db.made, "the control: the database is the old one")
	require.True(t, got.Made)
}

// Stopped half way is the usual end of a run that somebody cancels.
func TestUpIfNone_StoppedHalfWay(t *testing.T) {
	c := newStartingCopy(t, fourManifest)
	ctx, stop := context.WithCancel(context.Background())
	c.run.upErr, c.run.late = context.Canceled, true
	c.rt.onStatus = func() {
		if len(c.rt.runs) > 0 {
			stop()
		}
	}
	_, mine, err := c.o.UpIfNone(ctx, false)
	require.ErrorIs(t, err, context.Canceled)
	require.Error(t, ctx.Err(), "the control: it was stopped with containers there")
	c.rt.onStatus = nil
	c.end(mine)
	c.gone()
}

// A machine that is kept can have the records of a run that was killed, after a
// restart took its containers. This run makes them again under the same names.
func TestUpIfNone_MakesWhatOldRecordsName(t *testing.T) {
	c := newStartingCopy(t, fourManifest)
	c.up()
	c.rt.runs = map[string]keptService{}
	c.db.branches, c.db.existing = map[string]provider.Branch{}, map[string]provider.ExistingBranch{}
	time.Sleep(5 * time.Millisecond)
	_, mine, err := c.o.UpIfNone(context.Background(), false)
	require.NoError(t, err)
	c.stands()
	require.True(t, mine)
	c.end(mine)
	c.gone()
}

// The records and the moment of the lock come from one clock, which need not be
// right.
func TestUpIfNone_OnAMachineWhoseClockIsWrong(t *testing.T) {
	for name, year := range map[string]int{"behind": 2001, "ahead": 2091} {
		t.Run(name, func(t *testing.T) {
			c := newStartingCopy(t, fourManifest)
			c.o.opts.Clock = clock.NewFake(time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC))
			c.run.upErr = errors.New("web did not start")
			_, mine, err := c.o.UpIfNone(context.Background(), false)
			require.ErrorContains(t, err, "web did not start")
			require.True(t, mine, "the database is there")
			c.o.opts.Clock = clock.NewFake(time.Date(year, 1, 1, 0, 1, 0, 0, time.UTC))
			c.o.opts.Manifest.Services[0].Env = append(c.o.opts.Manifest.Services[0].Env, schema.EnvVar{Name: "SHOP_KEY"})
			_, mine, err = c.o.UpIfNone(context.Background(), false)
			require.ErrorContains(t, err, "SHOP_KEY")
			require.False(t, mine, "the record is a minute old")
		})
	}
}

// A record that an earlier run left open says nothing about this one.
func TestUpIfNone_RefusedWithAnOldRecordInTheJournal(t *testing.T) {
	c := newStartingCopy(t, fourManifest)
	c.up()
	c.rt.runs = map[string]keptService{}
	c.db.branches = map[string]provider.Branch{}
	time.Sleep(5 * time.Millisecond)
	c.o.opts.Manifest.Services[0].Env = append(c.o.opts.Manifest.Services[0].Env,
		schema.EnvVar{Name: "SHOP_KEY"})
	_, mine, err := c.o.UpIfNone(context.Background(), false)
	require.ErrorContains(t, err, "SHOP_KEY")
	require.False(t, mine)
}

func TestUpIfNone_LeavesADatabaseSomebodyElseMade(t *testing.T) {
	c := newStartingCopy(t, fourManifest)
	reg := extension.NewRegistry()
	reg.AddDatabaseProvider(&anyDBProvider{name: "acmedb", db: &heldDB{ownedOrderDB: c.db,
		held: []provider.Resource{{Kind: "branch", ID: "br-7", EnvID: theEnv}}}})
	reg.AddRuntimeProvider(keepingProvider{c.run})
	c.o.opts.Extensions = reg
	found, mine, err := c.o.UpIfNone(context.Background(), false)
	require.NoError(t, err)
	require.Equal(t, "the database br-7", found.Left)
	c.end(mine)
	c.stands()
}
