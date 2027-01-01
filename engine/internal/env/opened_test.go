package env

import (
	"cmp"
	"context"
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/pkg/extension"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Two web services, with a worker declared before them. The one that is opened
// comes last in the alphabet and starts last, because it depends on the other.
const twoAppsManifest = `
version: 1
name: two-apps
services:
  - name: jobs
    kind: worker
    command: node jobs.js
    build: {strategy: image, image: registry.invalid/jobs:1}
  - name: site
    kind: web
    path: site
    port: 3000
    depends_on: [api]
    build: {strategy: image, image: registry.invalid/site:1}
  - name: api
    kind: web
    path: api
    port: 4000
    build: {strategy: image, image: registry.invalid/api:1}
database:
  provider: acmedb
runtime:
  provider: acmert
`

// ownOrderRuntime lists services the way the real runtimes do: Up in the order they
// started, which is what the Kubernetes runtime returns, and Status by name.
type ownOrderRuntime struct {
	*fakeRT
	started []string
	missed  []provider.RunningService
	// fails is what the start answers beside the services.
	fails error
	// gone is a service that is no longer there, and unpublished one without an address.
	gone, unpublished string
}

func (r *ownOrderRuntime) list(names []string) []provider.RunningService {
	var out []provider.RunningService
	for _, name := range names {
		kind := "web"
		if name == "jobs" {
			kind = "worker"
		}
		s := provider.RunningService{Name: name, Kind: kind, Ready: true, State: "running"}
		if kind == "web" && name != r.unpublished {
			s.URL = "http://" + name + ".test"
		}
		if name != r.gone {
			out = append(out, s)
		}
	}
	return out
}

func (r *ownOrderRuntime) Up(ctx context.Context, spec provider.EnvSpec) (provider.Env, error) {
	env, err := r.fakeRT.Up(ctx, spec)
	env.Services = append(r.list(r.started), r.missed...)
	return env, cmp.Or(r.fails, err)
}

func (r *ownOrderRuntime) Status(_ context.Context, envID string) (provider.Env, error) {
	names := append([]string(nil), r.started...)
	sort.Strings(names)
	return provider.Env{EnvID: envID, Services: r.list(names)}, nil
}

type ownOrderProvider struct{ rt *ownOrderRuntime }

func (p ownOrderProvider) Name() string { return "acmert" }

func (p ownOrderProvider) Open(context.Context, extension.RuntimeConfig) (provider.Runtime, error) {
	return p.rt, nil
}

// siteDB records the address the sign in links are made for.
type siteDB struct {
	*fakeDB
	site string
}

func (d *siteDB) ConfigureAuthSite(_ context.Context, _ provider.Branch, url string) error {
	d.site = url
	return nil
}

func twoApps(t *testing.T) (*orderEnv, *ownOrderRuntime, *siteDB) {
	t.Helper()
	db := &siteDB{fakeDB: newFakeDB("acmedb")}
	env := orderFixtureWith(t, db, twoAppsManifest)
	rt := &ownOrderRuntime{fakeRT: env.rt.fakeRT, started: []string{"api", "jobs", "site"}}
	reg := extension.NewRegistry()
	reg.AddDatabaseProvider(&anyDBProvider{name: "acmedb", db: db})
	reg.AddRuntimeProvider(ownOrderProvider{rt})
	env.o.opts.Extensions = reg
	return env, rt, db
}

// The page list and the opened address must be of the same application. Each picked
// its own first web service, so an inspection could look for one application's pages
// at the other's address.
func TestTheOpenedAddressIsOfTheServiceWhosePagesAreListed(t *testing.T) {
	ctx := context.Background()
	env, _, db := twoApps(t)
	require.Equal(t, "site", coverage.Enumerate(env.o.opts.Root, env.o.opts.Manifest).Opened)

	up, err := env.o.Up(ctx)
	require.NoError(t, err)
	assert.Equal(t, "http://site.test", up.URL, "after af up")
	assert.Equal(t, "http://site.test", db.site, "where a sign in link leads")

	status, err := env.o.Status(ctx)
	require.NoError(t, err)
	assert.Equal(t, "http://site.test", status.URL, "in a later command")

	previous, release, err := bringPreviousUp(t, env)
	require.NoError(t, err)
	defer release()
	assert.Equal(t, "http://site.test", previous.url, "in the previous release")
}

// When that service has no address, the run has nothing to open. The other
// application is not a replacement: its pages are not the ones in the list.
func TestAnotherServiceIsNeverOpenedInItsPlace(t *testing.T) {
	ctx := context.Background()
	for _, how := range []string{"gone", "unpublished"} {
		env, rt, _ := twoApps(t)
		if how == "gone" {
			rt.gone = "site"
		} else {
			rt.unpublished = "site"
		}
		status, err := env.o.Status(ctx)
		require.NoError(t, err)
		require.NotEmpty(t, status.Services)
		assert.Empty(t, status.URL, how)

		_, release, err := bringPreviousUp(t, env)
		release()
		assert.ErrorContains(t, err, "no web service in the previous release answered", how)
	}
}

// The pages, the address and the service that markNotBuilt judges are one choice. The
// runtime lists its services in an order of its own.
func TestWhichServiceARunOpens(t *testing.T) {
	m := &schema.Manifest{Services: []schema.Service{
		{Name: "jobs", Kind: schema.ServiceWorker}, {Name: "site", Kind: schema.ServiceWeb}, {Name: "api", Kind: schema.ServiceWeb},
	}}
	web := func(name, url string) provider.RunningService {
		return provider.RunningService{Name: name, Kind: "web", URL: url}
	}
	for name, c := range map[string]struct {
		running   []provider.RunningService
		want, url string
	}{
		"the manifest's first, listed last":        {[]provider.RunningService{web("api", "http://api"), web("site", "http://site")}, "site", "http://site"},
		"it has no address":                        {[]provider.RunningService{web("api", "http://api"), web("site", "")}, "", ""},
		"it is gone":                               {[]provider.RunningService{web("api", "http://api")}, "", ""},
		"it is gone, and an unknown one is there":  {[]provider.RunningService{web("old", "http://old"), web("api", "http://api")}, "", ""},
		"an environment from before the manifest":  {[]provider.RunningService{{Name: "jobs", Kind: "worker"}, web("old", ""), web("shop", "http://shop"), web("blog", "http://blog")}, "shop", "http://shop"},
		"nothing with an address, nothing to open": {[]provider.RunningService{{Name: "jobs", Kind: "worker"}}, "", ""},
	} {
		got, url := openedService(m, c.running)
		assert.Equal(t, []string{c.want, c.url}, []string{got, url}, name)
	}
	got, url := openedService(nil, []provider.RunningService{web("site", "http://site")})
	assert.Equal(t, "", got+url, "no manifest")
}

func TestOptionalStatus(t *testing.T) {
	env, rt, _ := twoApps(t)
	env.o.opts.Manifest.Services[0].Optional = true
	rt.gone = "jobs"
	rt.missed = []provider.RunningService{{Name: "jobs", Kind: "worker", State: provider.NotStarted, Detail: "missing file\nsecond line"}}
	_, err := env.o.Up(t.Context())
	require.NoError(t, err)
	status, err := env.o.Status(t.Context())
	require.NoError(t, err)
	require.Len(t, status.Services, 3)
	require.Equal(t, "not started", status.Services[0].State)
	require.Equal(t, "missing file", status.Services[0].Detail)
	rt.gone = ""
	rt.missed = nil
	_, err = env.o.Up(t.Context())
	require.NoError(t, err)
	rt.gone = "jobs"
	status, err = env.o.Status(t.Context())
	require.NoError(t, err)
	require.Len(t, status.Services, 2, "the next start clears the old reason")
}
