package env

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/build"
	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/extension"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
	"github.com/antifailure/antifailure/engine/pkg/secret"
)

// What follows brings real environments up through Orchestrator.Up on a
// database provider that says what its branch's own platform services are,
// and reads what the runtime and the builder were actually handed. No daemon
// and no database: the fakes from the registered provider test answer for
// both, which keeps what is under test the engine's own wiring.
//
// The failure all of it guards: the application inside an environment read
// its Supabase address and keys from the secret chain, which holds
// production's, while its DATABASE_URL pointed at the environment's branch.

// The secret chain's values. Every one stands for production's.
var productionSecrets = map[string]string{
	"SUPABASE_URL":                  "https://prodprodprodprodprod.supabase.co",
	"NEXT_PUBLIC_SUPABASE_URL":      "https://prodprodprodprodprod.supabase.co",
	"NEXT_PUBLIC_SUPABASE_ANON_KEY": "production-anon-key-0001",
	"SUPABASE_SERVICE_ROLE_KEY":     "production-service-role-key-0002",
	"SUPABASE_SECRET_KEY":           "production-secret-key-0003",
	"STRIPE_KEY":                    "stripe-key-that-is-not-supabases-0004",
	"POSTGRES_URL":                  "postgres://postgres.prodprodprodprodprod:prod-password-0005@pooler.example.test:6543/postgres",
	"POSTGRES_PASSWORD":             "prod-password-0005",
}

// platformDB is fakeDB with a platform beside the database: each branch is a
// project with an address and keys of its own, derived from the environment
// so that two branches never share a value.
type platformDB struct {
	*fakeDB
	mu    sync.Mutex
	asked []string
	fail  error
}

func branchURL(envID string) string    { return "https://own-" + envID + ".platform.test" }
func branchAnon(envID string) string   { return "branch-anon-key-of-" + envID }
func branchSecret(envID string) string { return "branch-service-role-key-of-" + envID }

func (p *platformDB) Capabilities() provider.Caps {
	caps := p.fakeDB.Capabilities()
	caps.PooledEndpoints = true
	return caps
}

// ConnString gives the two modes different addresses, as a real platform
// does, so that a pooled name holding the direct address is a failure a test
// can see.
func (p *platformDB) ConnString(_ context.Context, b provider.Branch, mode provider.ConnMode) (secret.Value, error) {
	if mode == provider.ConnPooled {
		return secret.New("postgres://pooled.fake:6543/" + b.ProviderRef), nil
	}
	return secret.New("postgres://direct.fake:5432/" + b.ProviderRef), nil
}

func (p *platformDB) ServiceEnv(_ context.Context, b provider.Branch) (provider.ServiceEnv, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asked = append(p.asked, b.EnvID)
	if p.fail != nil {
		return provider.ServiceEnv{}, p.fail
	}
	return provider.ServiceEnv{
		Vars: map[string]secret.Value{
			"SUPABASE_URL":                  secret.New(branchURL(b.EnvID)),
			"NEXT_PUBLIC_SUPABASE_URL":      secret.New(branchURL(b.EnvID)),
			"VITE_SUPABASE_URL":             secret.New(branchURL(b.EnvID)),
			"NEXT_PUBLIC_SUPABASE_ANON_KEY": secret.New(branchAnon(b.EnvID)),
			"SUPABASE_SERVICE_ROLE_KEY":     secret.New(branchSecret(b.EnvID)),
		},
		// The branch has no key of the newer kind, so this name cannot be
		// supplied and must not be left holding production's.
		Unset:     []string{"SUPABASE_SECRET_KEY", "SUPABASE_PUBLISHABLE_KEY", "POSTGRES_PASSWORD"},
		PooledURL: []string{"POSTGRES_URL"},
		DirectURL: []string{"DIRECT_URL"},
		Public:    []string{"NEXT_PUBLIC_SUPABASE_URL", "VITE_SUPABASE_URL", "NEXT_PUBLIC_SUPABASE_ANON_KEY"},
		Scope: &provider.HostScope{
			Platform: "Supabase",
			Hosts:    []string{"own-" + b.EnvID + ".platform.test"},
			Suffixes: []string{".platform.test"},
			Origin:   []string{"production.platform.test"},
		},
	}, nil
}

type anyDBProvider struct {
	name string
	db   provider.Database
}

func (p *anyDBProvider) Name() string { return p.name }

func (p *anyDBProvider) Open(context.Context, extension.DatabaseConfig) (provider.Database, error) {
	return p.db, nil
}

const confinedManifest = `
version: 1
name: confined
services:
  - name: web
    kind: web
    command: node server.js
    port: 3000
    build:
      strategy: image
      image: registry.invalid/web:1
    env:
      - name: NEXT_PUBLIC_SUPABASE_URL
      - name: NEXT_PUBLIC_SUPABASE_ANON_KEY
      - name: SUPABASE_SERVICE_ROLE_KEY
      - name: SUPABASE_SECRET_KEY
      - name: STRIPE_KEY
  - name: worker
    kind: worker
    command: node worker.js
    build:
      strategy: image
      image: registry.invalid/worker:1
    env:
      - name: SUPABASE_URL
        value: https://prodprodprodprodprod.supabase.co
      - name: POSTGRES_URL
      - name: POSTGRES_PASSWORD
database:
  provider: acmedb
runtime:
  provider: acmert
  ttl: 30m
egress:
  default: block
  rules:
    - host: "*.platform.test"
      mode: allow
`

type confinedEnv struct {
	o        *Orchestrator
	rt       *fakeRT
	progress []string
	builds   map[string]build.Request
	mu       sync.Mutex
}

// confinedOrchestrator builds an orchestrator on db over a repository holding the given
// files, with the secret chain holding production's values.
func confinedOrchestrator(t *testing.T, db provider.Database, manifestYAML string, files map[string]string) *confinedEnv {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(body), 0o644))
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "antifailure.yaml"),
		[]byte(strings.TrimSpace(manifestYAML)+"\n"), 0o644))
	m, err := manifest.Load(filepath.Join(dir, "antifailure.yaml"))
	require.NoError(t, err)

	c := &confinedEnv{rt: &fakeRT{name: "acmert"}, builds: map[string]build.Request{}}
	reg := extension.NewRegistry()
	reg.AddDatabaseProvider(&anyDBProvider{name: "acmedb", db: db})
	reg.AddRuntimeProvider(&fakeRTProvider{name: "acmert", rt: c.rt})

	o, err := New(Options{
		Root: dir, Manifest: m, Branch: "feature/confined",
		Clock: clock.New(), Redactor: redact.New(),
		Progress: func(line string) {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.progress = append(c.progress, line)
		},
		Extensions: reg,
		Getenv:     func(string) string { return "" },
		Secrets:    secrets.NewChain(secrets.NewProvidedSource("production", productionSecrets)),
	})
	require.NoError(t, err)
	// The builder, replaced by one that records the request it was handed
	// and names the image the way the real one does.
	o.buildWith = func(_ context.Context, req build.Request) (build.Result, error) {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.builds[req.Service] = req
		return build.Result{Service: req.Service, ImageRef: build.ImageRef(req)}, nil
	}
	c.o = o
	return c
}

func serviceNamed(t *testing.T, spec provider.EnvSpec, name string) provider.ServiceSpec {
	t.Helper()
	for _, svc := range spec.Services {
		if svc.Name == name {
			return svc
		}
	}
	t.Fatalf("the runtime was given no service called %s", name)
	return provider.ServiceSpec{}
}

func revealEnv(env map[string]secret.Value) map[string]string {
	out := map[string]string{}
	for k, v := range env {
		out[k] = v.Reveal()
	}
	return out
}

func TestUp_GivesEveryServiceTheBranchsOwnValuesInPlaceOfProductions(t *testing.T) {
	db := &platformDB{fakeDB: newFakeDB("acmedb")}
	c := confinedOrchestrator(t, db, confinedManifest, nil)

	_, err := c.o.Up(context.Background())
	require.NoError(t, err)
	require.Len(t, c.rt.ups, 1)
	spec := c.rt.ups[0]
	envID := c.o.EnvID()

	web := revealEnv(serviceNamed(t, spec, "web").Env)
	require.Equal(t, branchURL(envID), web["NEXT_PUBLIC_SUPABASE_URL"])
	require.Equal(t, branchAnon(envID), web["NEXT_PUBLIC_SUPABASE_ANON_KEY"])
	require.Equal(t, branchSecret(envID), web["SUPABASE_SERVICE_ROLE_KEY"])
	// A conventional name the service never declared is still set: an
	// application reads names its manifest does not list.
	require.Equal(t, branchURL(envID), web["VITE_SUPABASE_URL"])
	// The name the branch cannot supply is GONE, not left at production's.
	_, kept := web["SUPABASE_SECRET_KEY"]
	require.False(t, kept, "SUPABASE_SECRET_KEY still holds %q", web["SUPABASE_SECRET_KEY"])
	// A variable that is none of the platform's business is exactly what the
	// secret chain said.
	require.Equal(t, productionSecrets["STRIPE_KEY"], web["STRIPE_KEY"])

	// The worker wrote production's address into the manifest as a literal,
	// which is a second way to hold it, and gets the branch's all the same.
	worker := revealEnv(serviceNamed(t, spec, "worker").Env)
	require.Equal(t, branchURL(envID), worker["SUPABASE_URL"])

	// The connection string under its other names. The worker read
	// production's from POSTGRES_URL; it now holds the address this
	// environment's services reach the branch at, which is the one the
	// runtime hands out under the manifest's own name. A name nobody declared
	// is set as well, and the password with no port to go with it is gone.
	require.Equal(t, spec.DatabaseURL.Reveal(), worker["POSTGRES_URL"])
	require.Equal(t, spec.MigrationDatabaseURL.Reveal(), worker["DIRECT_URL"])
	require.Equal(t, spec.DatabaseURL.Reveal(), web["POSTGRES_URL"])
	require.NotEmpty(t, worker["POSTGRES_URL"])
	require.NotEqual(t, worker["POSTGRES_URL"], worker["DIRECT_URL"],
		"the fixture hands out one address for both modes, so this cannot tell them apart")
	require.NotContains(t, worker["POSTGRES_URL"], "prod")
	require.NotContains(t, worker, "POSTGRES_PASSWORD")

	// The property itself, stated over everything the runtime was handed: no
	// service holds any production value under any name the platform owns.
	owned := map[string]bool{
		"SUPABASE_SECRET_KEY": true, "SUPABASE_PUBLISHABLE_KEY": true,
		"POSTGRES_URL": true, "DIRECT_URL": true, "POSTGRES_PASSWORD": true,
	}
	for name := range mustServiceEnv(t, db, envID).Vars {
		owned[name] = true
	}
	for _, svc := range spec.Services {
		for name, value := range svc.Env {
			if !owned[name] {
				continue
			}
			for prodName, prod := range productionSecrets {
				require.NotEqual(t, prod, value.Reveal(),
					"%s holds production's %s under %s", svc.Name, prodName, name)
			}
		}
	}

	// The confinement travels beside the policy, and the policy is the
	// manifest's own, untouched.
	require.Equal(t, []provider.HostScope{{
		Platform: "Supabase", Hosts: []string{"own-" + envID + ".platform.test"},
		Suffixes: []string{".platform.test"}, Origin: []string{"production.platform.test"},
	}}, spec.HostScopes)
	require.Equal(t, []schema.EgressRule{{Host: "*.platform.test", Mode: schema.ModeAllow}}, spec.Egress.Rules)

	// The branch's keys are credentials and are redacted wherever a line is
	// printed, and the operator is told what happened without being told a
	// value.
	require.NotContains(t, c.o.opts.Redactor.String("key="+branchSecret(envID)), branchSecret(envID))
	said := strings.Join(c.progress, "\n")
	require.Contains(t, said, "this environment's own Supabase address and keys")
	require.Contains(t, said, "web: removed SUPABASE_SECRET_KEY")
	require.NotContains(t, said, "SUPABASE_PUBLISHABLE_KEY", "a name no service declared was reported as removed")
	for _, value := range []string{branchSecret(envID), branchAnon(envID), productionSecrets["SUPABASE_SERVICE_ROLE_KEY"]} {
		require.NotContains(t, said, value)
	}
}

func mustServiceEnv(t *testing.T, db *platformDB, envID string) provider.ServiceEnv {
	t.Helper()
	env, err := db.ServiceEnv(context.Background(), provider.Branch{EnvID: envID})
	require.NoError(t, err)
	return env
}

// A second af up of the same environment. The first version of this wrote an
// allow rule for the branch into the manifest's own egress section, in place,
// so each start prepended one more.
func TestUp_ASecondStartAddsNothingToThePolicy(t *testing.T) {
	db := &platformDB{fakeDB: newFakeDB("acmedb")}
	c := confinedOrchestrator(t, db, confinedManifest, nil)

	for i := 0; i < 3; i++ {
		_, err := c.o.Up(context.Background())
		require.NoError(t, err)
	}
	require.Len(t, c.rt.ups, 3)
	for _, spec := range c.rt.ups {
		require.Len(t, spec.HostScopes, 1)
		require.Len(t, spec.Egress.Rules, 1)
	}
	require.Len(t, c.o.opts.Manifest.Egress.Rules, 1, "the manifest's own rules were written to")
}

// A manifest with no egress section. The first version added the branch's
// allow rule only when there was a section to add it to, so this environment
// could not reach its own project.
func TestUp_AManifestWithNoEgressSectionIsStillConfinedToItsOwnProject(t *testing.T) {
	db := &platformDB{fakeDB: newFakeDB("acmedb")}
	withoutEgress := confinedManifest[:strings.Index(confinedManifest, "egress:")]
	c := confinedOrchestrator(t, db, withoutEgress, nil)

	_, err := c.o.Up(context.Background())
	require.NoError(t, err)
	spec := c.rt.ups[0]
	// Loading a manifest with no section gives it an empty one, so there is
	// no rule anywhere for the branch's host and nothing to add one to.
	require.Empty(t, c.o.opts.Manifest.Egress.Rules)
	require.Empty(t, spec.Egress.Rules)
	require.Len(t, spec.HostScopes, 1)
	require.Equal(t, "own-"+c.o.EnvID()+".platform.test", spec.HostScopes[0].Hosts[0])
}

// The mutation the first tests did not catch. A provider that cannot say what
// the branch's keys are must fail the environment: carrying on starts the
// application on the secret chain's values, and those are production's.
func TestUp_AProviderThatCannotSupplyTheBranchsKeysFailsTheEnvironment(t *testing.T) {
	refused := errors.New("the token cannot read the branch project's API keys")
	db := &platformDB{fakeDB: newFakeDB("acmedb"), fail: refused}
	c := confinedOrchestrator(t, db, confinedManifest, nil)

	_, err := c.o.Up(context.Background())
	require.ErrorIs(t, err, refused)
	require.Empty(t, c.rt.ups, "the environment was started anyway, on the secret chain's values")
	require.Empty(t, c.builds, "an image was built for an environment that could not be confined")
	require.NotEmpty(t, db.asked)
}

// Every provider whose branch is only a database, which is all of them but
// one. Nothing about what a service is given, or what the sidecar is told,
// may differ from before this existed.
func TestUp_AProviderWithNoPlatformChangesNothing(t *testing.T) {
	c := confinedOrchestrator(t, newFakeDB("acmedb"), confinedManifest, nil)

	_, err := c.o.Up(context.Background())
	require.NoError(t, err)
	spec := c.rt.ups[0]

	require.Equal(t, map[string]string{
		"NEXT_PUBLIC_SUPABASE_URL":      productionSecrets["NEXT_PUBLIC_SUPABASE_URL"],
		"NEXT_PUBLIC_SUPABASE_ANON_KEY": productionSecrets["NEXT_PUBLIC_SUPABASE_ANON_KEY"],
		"SUPABASE_SERVICE_ROLE_KEY":     productionSecrets["SUPABASE_SERVICE_ROLE_KEY"],
		"SUPABASE_SECRET_KEY":           productionSecrets["SUPABASE_SECRET_KEY"],
		"STRIPE_KEY":                    productionSecrets["STRIPE_KEY"],
	}, revealEnv(serviceNamed(t, spec, "web").Env))
	require.Equal(t, map[string]string{
		"SUPABASE_URL":      productionSecrets["SUPABASE_URL"],
		"POSTGRES_URL":      productionSecrets["POSTGRES_URL"],
		"POSTGRES_PASSWORD": productionSecrets["POSTGRES_PASSWORD"],
	}, revealEnv(serviceNamed(t, spec, "worker").Env))
	require.Nil(t, spec.HostScopes)
	require.NotContains(t, strings.Join(c.progress, "\n"), "own")
}

// ---------------------------------------------------------------------------
// Builds
// ---------------------------------------------------------------------------

const builtManifest = `
version: 1
name: built
services:
  - name: web
    kind: web
    path: web
    command: node server.js
    port: 3000
    build:
      args:
        NEXT_PUBLIC_SUPABASE_URL: https://prodprodprodprodprod.supabase.co
        RELEASE: r42
    env:
      - name: NEXT_PUBLIC_SUPABASE_URL
      - name: SUPABASE_SERVICE_ROLE_KEY
  - name: site
    kind: web
    path: site
    command: node server.js
    port: 3001
  - name: worker
    kind: worker
    path: worker
    command: node worker.js
    env:
      - name: SUPABASE_URL
  - name: api
    kind: web
    path: api
    command: node api.js
    port: 3002
    env:
      - name: NEXT_PUBLIC_SUPABASE_URL
      - name: NEXT_PUBLIC_SUPABASE_ANON_KEY
database:
  provider: acmedb
runtime:
  provider: acmert
  ttl: 30m
`

const nodePackage = `{"name":"app","scripts":{"build":"next build","start":"node server.js"}}`

var builtFiles = map[string]string{
	"web/package.json":      nodePackage,
	"web/package-lock.json": `{"lockfileVersion":3}`,
	// site declares nothing in the manifest. A dotenv file in its directory
	// sets the public key, which is where its bundle would take production's
	// from.
	"site/package.json":      nodePackage,
	"site/package-lock.json": `{"lockfileVersion":3}`,
	"site/.env.production":   "# committed\nexport NEXT_PUBLIC_SUPABASE_ANON_KEY=production-anon-key-0001\nOTHER=1\n",
	// worker reads only a name no browser sees.
	"worker/package.json":      nodePackage,
	"worker/package-lock.json": `{"lockfileVersion":3}`,
	// api has a Dockerfile of its own, which declares one of the two public
	// names it reads.
	"api/package.json": nodePackage,
	"api/Dockerfile": "FROM node:22\nARG NEXT_PUBLIC_SUPABASE_URL\n" +
		"ENV NEXT_PUBLIC_SUPABASE_URL=$NEXT_PUBLIC_SUPABASE_URL\nCOPY . .\nRUN npm run build\n",
}

// The other mutation the first tests did not catch: the public values handed
// to the build and not applied by it. A build argument no ARG declares is
// discarded, so what is asserted is the request as the builder receives it,
// Dockerfile and arguments together.
func TestUp_BuildsABrowserBundleWithTheBranchsAddressAndNotProductions(t *testing.T) {
	db := &platformDB{fakeDB: newFakeDB("acmedb")}
	c := confinedOrchestrator(t, db, builtManifest, builtFiles)
	_, err := c.o.Up(context.Background())
	require.NoError(t, err)
	envID := c.o.EnvID()

	web := c.builds["web"]
	// The branch's value, replacing the one the manifest's own build
	// arguments carried, and the unrelated argument beside it kept.
	require.Equal(t, map[string]string{
		"NEXT_PUBLIC_SUPABASE_URL": branchURL(envID), "RELEASE": "r42",
	}, web.Args)
	declared := "ARG NEXT_PUBLIC_SUPABASE_URL\nENV NEXT_PUBLIC_SUPABASE_URL=$NEXT_PUBLIC_SUPABASE_URL\n"
	require.Contains(t, web.Dockerfile, declared, "the argument is passed and nothing in the Dockerfile declares it")
	require.Less(t, strings.Index(web.Dockerfile, declared), strings.Index(web.Dockerfile, "run build"),
		"the variable is declared after the build script that has to read it")
	// The key that bypasses row level security is never a build argument,
	// though the service declares it.
	require.NotContains(t, web.Dockerfile, "SERVICE_ROLE")
	require.NotContains(t, fmt.Sprint(web.Args), branchSecret(envID))
	// The manifest's own map is not written through: the next environment
	// built from it would inherit this branch's address.
	require.Equal(t, "https://prodprodprodprodprod.supabase.co",
		c.o.opts.Manifest.Services[0].Build.Args["NEXT_PUBLIC_SUPABASE_URL"])

	// Named by a dotenv file in its directory and by nothing in the manifest.
	site := c.builds["site"]
	require.Equal(t, map[string]string{"NEXT_PUBLIC_SUPABASE_ANON_KEY": branchAnon(envID)}, site.Args)
	require.Contains(t, site.Dockerfile, "ARG NEXT_PUBLIC_SUPABASE_ANON_KEY\n")

	// A Dockerfile the repository wrote gets what it declares and is told
	// about what it does not.
	api := c.builds["api"]
	require.Equal(t, map[string]string{"NEXT_PUBLIC_SUPABASE_URL": branchURL(envID)}, api.Args)
	require.Empty(t, api.Dockerfile, "the repository's own Dockerfile was replaced")
	require.Contains(t, strings.Join(c.progress, "\n"),
		"api: its Dockerfile declares no ARG for NEXT_PUBLIC_SUPABASE_ANON_KEY")

	// A service whose build reads none of it is built exactly as it would be
	// with no platform at all, so one image serves every environment.
	worker := c.builds["worker"]
	require.Empty(t, worker.Args)
	require.NotContains(t, worker.Dockerfile, "ARG ")

	plain := confinedOrchestrator(t, newFakeDB("acmedb"), builtManifest, builtFiles)
	_, err = plain.o.Up(context.Background())
	require.NoError(t, err)
	require.Equal(t, plain.builds["worker"].Dockerfile, worker.Dockerfile)
	require.Equal(t, plain.builds["worker"].Args, worker.Args)
	// And with no platform every build is the one it always was.
	require.Equal(t, map[string]string{
		"NEXT_PUBLIC_SUPABASE_URL": "https://prodprodprodprodprod.supabase.co", "RELEASE": "r42",
	}, plain.builds["web"].Args)
	require.NotContains(t, plain.builds["web"].Dockerfile, "ARG ")
	require.Empty(t, plain.builds["site"].Args)
	require.Empty(t, plain.builds["api"].Args)

	// What the runtime ran is what was built.
	require.Equal(t, build.ImageRef(web), serviceNamed(t, c.rt.ups[0], "web").Image)
}

func TestPublicBuildEnv_OnlyWhatTheServiceReadsAndTheBranchSupplies(t *testing.T) {
	t.Parallel()
	pe := &provider.ServiceEnv{
		Vars: map[string]secret.Value{
			"NEXT_PUBLIC_A": secret.New("a"), "VITE_B": secret.New("b"), "SECRET_C": secret.New("c"),
		},
		Public: []string{"VITE_B", "NEXT_PUBLIC_A", "NEXT_PUBLIC_MISSING"},
	}
	svc := schema.Service{Env: []schema.EnvVar{
		{Name: "VITE_B"}, {Name: "NEXT_PUBLIC_A"}, {Name: "SECRET_C"}, {Name: "NEXT_PUBLIC_MISSING"},
	}}
	// Sorted, so the Dockerfile and therefore the image name do not depend on
	// the order a map was walked in. Nothing outside Public, and nothing the
	// branch has no value for.
	require.Equal(t, []string{"NEXT_PUBLIC_A", "VITE_B"}, publicBuildEnv(pe, svc, noFiles{}, ""))
	require.Nil(t, publicBuildEnv(pe, schema.Service{}, noFiles{}, ""))
	require.Nil(t, publicBuildEnv(nil, svc, noFiles{}, ""))
}

type noFiles struct{}

func (noFiles) Read(string) ([]byte, bool) { return nil, false }

// ---------------------------------------------------------------------------
// The other two paths that assemble what a service is given
// ---------------------------------------------------------------------------

// The previous release a rolling deploy check starts runs on a branch of its
// own, which is a project of its own. The first version of this left it
// reading the secret chain, so the check compared two releases that were both
// talking to production.
func TestThePreviousReleaseIsConfinedToItsOwnBranch(t *testing.T) {
	db := &platformDB{fakeDB: newFakeDB("acmedb")}
	c := confinedOrchestrator(t, db, builtManifest, builtFiles)
	ctx := context.Background()
	s, err := c.o.open(ctx, "test")
	require.NoError(t, err)
	t.Cleanup(s.close)

	// The check builds the previous commit once, before either of its
	// branches exists, and starts those services twice.
	first, err := c.o.buildPreviousRelease(ctx, s, c.o.opts.Root, c.o.opts.Manifest, nil)
	require.NoError(t, err)
	in := previousRelease{
		envID: c.o.envID + rollingControlSuffix, tree: c.o.opts.Root,
		manifest: c.o.opts.Manifest, specs: first,
	}
	branch := provider.Branch{EnvID: in.envID, ProviderRef: "branch-" + in.envID}
	prev := c.o.previousOrchestrator(in.envID, c.o.opts.Root, in.manifest)

	spec, err := c.o.previousSpec(ctx, s, prev, in, branch, secret.New("postgres://fake/b"))
	require.NoError(t, err)
	require.Equal(t, []string{in.envID}, db.asked, "the provider was not asked about the check's own branch")

	web := revealEnv(serviceNamed(t, spec, "web").Env)
	// This branch's values, which are not the main environment's and are not
	// the secret chain's.
	require.Equal(t, branchURL(in.envID), web["NEXT_PUBLIC_SUPABASE_URL"])
	require.Equal(t, branchSecret(in.envID), web["SUPABASE_SERVICE_ROLE_KEY"])
	require.Equal(t, branchURL(in.envID), revealEnv(serviceNamed(t, spec, "worker").Env)["SUPABASE_URL"])
	require.Equal(t, []provider.HostScope{{
		Platform: "Supabase", Hosts: []string{"own-" + in.envID + ".platform.test"},
		Suffixes: []string{".platform.test"}, Origin: []string{"production.platform.test"},
	}}, spec.HostScopes)

	// The bundle was built again for this branch, with this branch's address,
	// and that is the image the previous release runs. A service with no
	// bundle keeps the image the first build made.
	require.Equal(t, branchURL(in.envID), c.builds["web"].Args["NEXT_PUBLIC_SUPABASE_URL"])
	require.Equal(t, build.ImageRef(c.builds["web"]), serviceNamed(t, spec, "web").Image)
	require.NotEqual(t, serviceNamed(t, provider.EnvSpec{Services: first}, "web").Image,
		serviceNamed(t, spec, "web").Image)
	require.Equal(t, serviceNamed(t, provider.EnvSpec{Services: first}, "worker").Image,
		serviceNamed(t, spec, "worker").Image)

	// The services given to the check are not written through: the same ones
	// start again for the check's other branch.
	for _, svc := range in.specs {
		for name, value := range svc.Env {
			require.NotContains(t, value.Reveal(), "branch-", "%s.%s", svc.Name, name)
			require.NotContains(t, value.Reveal(), "platform.test", "%s.%s", svc.Name, name)
		}
	}

	// A provider that cannot say fails the check's environment too.
	db.fail = errors.New("refused")
	_, err = c.o.previousSpec(ctx, s, prev, in, branch, secret.New("postgres://fake/b"))
	require.ErrorIs(t, err, db.fail)
}

// The same path on a provider with no platform: the secret chain's values and
// the images the first build made, as before.
func TestThePreviousReleaseOnAProviderWithNoPlatformIsUnchanged(t *testing.T) {
	c := confinedOrchestrator(t, newFakeDB("acmedb"), builtManifest, builtFiles)
	ctx := context.Background()
	s, err := c.o.open(ctx, "test")
	require.NoError(t, err)
	t.Cleanup(s.close)

	first, err := c.o.buildPreviousRelease(ctx, s, c.o.opts.Root, c.o.opts.Manifest, nil)
	require.NoError(t, err)
	builds := len(c.builds)
	in := previousRelease{
		envID: c.o.envID + rollingControlSuffix, tree: c.o.opts.Root,
		manifest: c.o.opts.Manifest, specs: first,
	}
	branch := provider.Branch{EnvID: in.envID, ProviderRef: "branch-" + in.envID}
	prev := c.o.previousOrchestrator(in.envID, c.o.opts.Root, in.manifest)
	c.builds = map[string]build.Request{}

	spec, err := c.o.previousSpec(ctx, s, prev, in, branch, secret.New("postgres://fake/b"))
	require.NoError(t, err)
	require.Equal(t, productionSecrets["NEXT_PUBLIC_SUPABASE_URL"],
		revealEnv(serviceNamed(t, spec, "web").Env)["NEXT_PUBLIC_SUPABASE_URL"])
	require.Nil(t, spec.HostScopes)
	require.NotZero(t, builds)
	require.Empty(t, c.builds, "nothing is built a second time when there is no platform to build for")
	for _, svc := range first {
		require.Equal(t, svc.Image, serviceNamed(t, spec, svc.Name).Image)
	}
}

// TestPlatformBuild_AGeneratedBuildStillLearnsANameFromADotenvFileItLeavesOut
// verifies that a generated build still learns the variable name from a
// dotenv file even though the file is excluded from the build context by
// GeneratedBuildExcludes. The context alone would lose the name; the fix
// reads the names from disk and passes them as build arguments with this
// environment's own values.
func TestPlatformBuild_AGeneratedBuildStillLearnsANameFromADotenvFileItLeavesOut(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"app","scripts":{"build":"next build","start":"node server.js"}}`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".env.local"), []byte("NEXT_PUBLIC_SUPABASE_URL=https://production.example\n"), 0o644))

	// Build a real context the way a generated build does: with GeneratedBuildExcludes.
	ig, err := build.ParseIgnore(strings.NewReader(""))
	require.NoError(t, err)
	ig, err = ig.With(build.GeneratedBuildExcludes...)
	require.NoError(t, err)
	bctx, err := build.NewContext(build.ContextOptions{Root: dir, Ignore: ig, Service: "web"})
	require.NoError(t, err)

	// The dotenv file must be excluded from the context.
	require.False(t, bctx.Has(".env.local"), "the file is out of the image")

	pe := &provider.ServiceEnv{
		Vars: map[string]secret.Value{
			"NEXT_PUBLIC_SUPABASE_URL": secret.New("https://branch.example"),
		},
		Public: []string{"NEXT_PUBLIC_SUPABASE_URL"},
	}
	svc := schema.Service{}

	// With buildEnvFiles (the fix), the name is learned from disk.
	names := publicBuildEnv(pe, svc, buildEnvFiles(&build.Buildpack{}, bctx, dir), "")
	require.Equal(t, []string{"NEXT_PUBLIC_SUPABASE_URL"}, names)

	// With the raw context (no fix), the name is lost.
	names = publicBuildEnv(pe, svc, bctx, "")
	require.Nil(t, names, "the context alone would have lost the name, so the first assertion is not vacuous")
}

// TestBuildEnvFiles_ADockerfileOfYourOwnReadsOnlyWhatIsInItsContext
// verifies that for a user-written Dockerfile (generated == nil),
// buildEnvFiles returns the context itself, so a file left out by
// .dockerignore still cannot decide that build.
func TestBuildEnvFiles_ADockerfileOfYourOwnReadsOnlyWhatIsInItsContext(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"app"}`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".env.local"), []byte("NEXT_PUBLIC_SUPABASE_URL=https://production.example\n"), 0o644))

	ig, err := build.ParseIgnore(strings.NewReader(""))
	require.NoError(t, err)
	bctx, err := build.NewContext(build.ContextOptions{Root: dir, Ignore: ig, Service: "web"})
	require.NoError(t, err)

	// generated == nil means a user-written Dockerfile.
	files := buildEnvFiles(nil, bctx, dir)
	// The interface values must be equal (same underlying value).
	require.Equal(t, bctx, files, "a user-written Dockerfile keeps the rule that only the context decides")
}

// TestDotenvOnDisk_ReadsOnlyTheDotenvFilesAndOnlyInsideTheRoot
// verifies that dotenvOnDisk only reads the four dotenv files and only
// inside the root directory. It refuses other files, paths outside the
// root, absolute paths, and symbolic links.
func TestDotenvOnDisk_ReadsOnlyTheDotenvFilesAndOnlyInsideTheRoot(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, ".env.local"), []byte("A=1\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(root, "secret.txt"), []byte("secret\n"), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "sub"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "sub", ".env"), []byte("B=2\n"), 0o644))

	// A sibling directory outside the root holding .env. The two temporary
	// directories share a parent, so the relative path below really names it.
	outside := t.TempDir()
	require.Equal(t, filepath.Dir(root), filepath.Dir(outside))
	require.NoError(t, os.WriteFile(filepath.Join(outside, ".env"), []byte("OUTSIDE=1\n"), 0o644))

	d := dotenvOnDisk{root: root}

	// Allowed: .env.local at root.
	data, ok := d.Read(".env.local")
	require.True(t, ok)
	require.Contains(t, string(data), "A=1")

	// Allowed: sub/.env (last segment is .env).
	data, ok = d.Read("sub/.env")
	require.True(t, ok)
	require.Contains(t, string(data), "B=2")

	// Not allowed: secret.txt (not a dotenv file).
	data, ok = d.Read("secret.txt")
	require.False(t, ok)
	require.Nil(t, data)

	// Not allowed: path escaping the root.
	data, ok = d.Read("../" + filepath.Base(outside) + "/.env")
	require.False(t, ok)
	require.Nil(t, data)

	// Not allowed: absolute path.
	absPath := filepath.Join(root, ".env.local")
	data, ok = d.Read(absPath)
	require.False(t, ok)
	require.Nil(t, data)

	// Not allowed: symbolic link named like a dotenv file pointing outside.
	if runtime.GOOS != "windows" {
		linkPath := filepath.Join(root, ".env.production")
		require.NoError(t, os.Symlink(filepath.Join(root, "secret.txt"), linkPath))
		data, ok = d.Read(".env.production")
		require.False(t, ok, "a symbolic link named .env.production pointing at secret.txt is not followed")
		require.Nil(t, data)
	}
}

// TestDotenvOnDisk_NeverPutsAValueInABuildArgument
// verifies that the values from the dotenv file on disk are never used;
// only the names are used, and each is given this environment's own value
// as a build argument.
func TestDotenvOnDisk_NeverPutsAValueInABuildArgument(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"app","scripts":{"build":"next build","start":"node server.js"}}`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "package-lock.json"), []byte(`{"lockfileVersion":3}`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".env.local"), []byte("NEXT_PUBLIC_SUPABASE_URL=https://production.example\n"), 0o644))

	// Build a generated buildpack the way the existing tests do.
	ig, err := build.ParseIgnore(strings.NewReader(""))
	require.NoError(t, err)
	ig, err = ig.With(build.GeneratedBuildExcludes...)
	require.NoError(t, err)
	bctx, err := build.NewContext(build.ContextOptions{Root: dir, Ignore: ig, Service: "web"})
	require.NoError(t, err)

	bp, ok := build.DetectBuildpack(bctx, ".", "node server.js", 3000)
	require.True(t, ok, "the tree is a Node project, so a build is generated for it")

	pe := &provider.ServiceEnv{
		Vars: map[string]secret.Value{
			"NEXT_PUBLIC_SUPABASE_URL": secret.New("https://branch.example"),
		},
		Public: []string{"NEXT_PUBLIC_SUPABASE_URL"},
	}
	svc := schema.Service{}

	req := build.Request{Service: "web", Context: bctx, EnvID: "test-env"}
	missing := platformBuild(&req, pe, svc, buildEnvFiles(bp, bctx, dir), "", bp)

	// No missing arguments for a generated build.
	require.Empty(t, missing)

	// The build argument must be this environment's value, not the dotenv file's.
	require.Equal(t, "https://branch.example", req.Args["NEXT_PUBLIC_SUPABASE_URL"])

	// No value in req.Args may contain the production value from the dotenv file.
	for _, v := range req.Args {
		require.NotContains(t, v, "production.example", "a build argument must never contain the dotenv file's value")
	}
}

// The container a migration rehearsal runs the service's own tool in. It
// boots the application, so it is given the rehearsal branch's keys and not
// production's.
func TestTheMigrationRehearsalIsGivenItsOwnBranchsKeys(t *testing.T) {
	db := &platformDB{fakeDB: newFakeDB("acmedb")}
	m := strings.Replace(confinedManifest, "    command: node server.js\n",
		"    command: node server.js\n    migrate: npx prisma migrate deploy\n", 1)
	// The migrating service reads production's connection string under a
	// second name, as an application wired by an integration does.
	m = strings.Replace(m, "      - name: STRIPE_KEY\n", "      - name: STRIPE_KEY\n      - name: POSTGRES_URL\n", 1)
	c := confinedOrchestrator(t, db, m, nil)
	ctx := context.Background()
	s, err := c.o.open(ctx, "test")
	require.NoError(t, err)
	t.Cleanup(s.close)

	branch := provider.Branch{EnvID: "rehearsal", ProviderRef: "branch-rehearsal"}
	applier, why, err := c.o.applierFor(ctx, s, insights.MigrationSet{Tool: insights.ToolPrisma}, branch)
	require.NoError(t, err, why)
	container, ok := applier.(*insights.ContainerApplier)
	require.True(t, ok, "expected the service's own tool in a container, got %T: %s", applier, why)

	env := revealEnv(container.Env)
	require.Equal(t, branchURL("rehearsal"), env["NEXT_PUBLIC_SUPABASE_URL"])
	require.Equal(t, branchSecret("rehearsal"), env["SUPABASE_SERVICE_ROLE_KEY"])
	require.NotContains(t, env, "SUPABASE_SECRET_KEY")
	require.Equal(t, productionSecrets["STRIPE_KEY"], env["STRIPE_KEY"])
	// The tool is handed the rehearsal branch's connection string under the
	// name the manifest chose, when it runs. Any other name for one is
	// removed rather than left holding production's.
	require.NotContains(t, env, "POSTGRES_URL")
	require.NotContains(t, env, "POSTGRES_PASSWORD")

	// And a provider that cannot say fails the rehearsal rather than running
	// the migration tool with production's keys.
	db.fail = errors.New("refused")
	_, _, err = c.o.applierFor(ctx, s, insights.MigrationSet{Tool: insights.ToolPrisma}, branch)
	require.ErrorIs(t, err, db.fail)
}
