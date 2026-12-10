package policy

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The references are twenty lower case letters, which is what Supabase issues.
const (
	ownRef     = "ownownownownownownow"
	siblingRef = "siblingsiblingsiblin"
	prodRef    = "prodprodprodprodprod"

	ownHost     = ownRef + ".supabase.co"
	siblingHost = siblingRef + ".supabase.co"
	prodHost    = prodRef + ".supabase.co"
)

// supabaseScope is the scope the Supabase provider hands the sidecar for an
// environment whose branch project is ownRef and whose parent is prodRef.
func supabaseScope(t *testing.T) Scope {
	t.Helper()
	sc, ok := PlatformScope(schema.DBSupabase, []string{ownRef}, prodRef)
	require.True(t, ok)
	return sc
}

func scoped(t *testing.T, e *schema.Egress, scopes ...Scope) *Engine {
	t.Helper()
	eng, err := NewScoped(e, scopes)
	require.NoError(t, err)
	return eng
}

func https(host string) Request {
	return Request{Host: host, TLS: true, Method: "GET", Path: "/rest/v1/profiles"}
}

// The failure this file exists for, as one table. With a database on Supabase
// the manifest af init wrote allowed *.supabase.co, the environment held
// production's API address, and the sidecar let the request through. Every row
// is a manifest that would let a sibling project out if the scope were applied
// as a rule, and the first version of this change handled only the first row.
func TestAScope_RefusesAnotherProjectWhateverTheManifestSays(t *testing.T) {
	t.Parallel()
	manifests := map[string]*schema.Egress{
		"no egress section at all": nil,
		"the wildcard af init used to write": {Default: schema.ModeBlock, Rules: []schema.EgressRule{
			rule("*.supabase.co", schema.ModeAllow), rule("*.supabase.in", schema.ModeAllow)}},
		"a default of allow and no rule": {Default: schema.ModeAllow},
		"a rule for every host": {Default: schema.ModeBlock, Rules: []schema.EgressRule{
			rule("*", schema.ModeAllow)}},
		"a wildcard wider than the platform's": {Default: schema.ModeBlock, Rules: []schema.EgressRule{
			rule("*.co", schema.ModeAllow)}},
		"a star for the top level domain": {Default: schema.ModeBlock, Rules: []schema.EgressRule{
			rule("*.supabase.*", schema.ModeAllow)}},
		"a star for the project": {Default: schema.ModeBlock, Rules: []schema.EgressRule{
			rule("*.supabase.co", schema.ModeAllow, paths("/rest"))}},
		"an exact rule for some other host": {Default: schema.ModeAllow, Rules: []schema.EgressRule{
			rule("api.stripe.com", schema.ModeAllow)}},
		"a sandbox wildcard": {Default: schema.ModeBlock, Rules: []schema.EgressRule{
			rule("*.supabase.co", schema.ModeSandbox, func(r *schema.EgressRule) { r.Credential = "K" })}},
	}
	for name, egress := range manifests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eng := scoped(t, egress, supabaseScope(t))
			for _, host := range []string{
				siblingHost, prodHost,
				"db." + prodRef + ".supabase.co",
				prodRef + ".storage.supabase.co",
				siblingRef + ".supabase.in",
				strings.ToUpper(prodHost),
				prodHost + ".",
			} {
				d := eng.Evaluate(https(host))
				require.Equal(t, schema.ModeBlock, d.Mode, "%s was let out as %s", host, d.Mode)
				require.False(t, d.Allowed(), host)
				require.True(t, d.ScopeDecided(), host)
			}
		})
	}
}

func TestAScope_AllowsTheEnvironmentsOwnProjectWhateverTheManifestSays(t *testing.T) {
	t.Parallel()
	manifests := map[string]*schema.Egress{
		// The case that used to be an environment unable to reach its own
		// project: the rule was added to the egress section and a manifest
		// without one had nowhere to add it.
		"no egress section at all":       nil,
		"a default of block and no rule": {Default: schema.ModeBlock},
		"a wildcard that blocks the platform": {Default: schema.ModeBlock, Rules: []schema.EgressRule{
			rule("*.supabase.co", schema.ModeBlock)}},
		"a wildcard that mocks the platform": {Default: schema.ModeBlock, Rules: []schema.EgressRule{
			rule("*.supabase.co", schema.ModeMock)}},
		"a rule for every host that blocks": {Default: schema.ModeBlock, Rules: []schema.EgressRule{
			rule("*", schema.ModeBlock)}},
	}
	for name, egress := range manifests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eng := scoped(t, egress, supabaseScope(t))
			for _, host := range []string{
				ownHost, "db." + ownRef + ".supabase.co", ownRef + ".storage.supabase.co",
				ownRef + ".functions.supabase.co", strings.ToUpper(ownHost), ownHost + ".",
			} {
				d := eng.Evaluate(https(host))
				require.Equal(t, schema.ModeAllow, d.Mode, host)
				require.True(t, d.Allowed(), host)
				require.Contains(t, d.Reason(), "this environment's own Supabase project")
			}
		})
	}
}

// The one way past a scope, and it is deliberate: a rule that names the other
// project's host and nothing else. A wildcard covers a project by covering
// every project; an exact host is somebody choosing that one.
func TestAScope_GivesWayToARuleNamingTheExactHost(t *testing.T) {
	t.Parallel()
	eng := scoped(t, &schema.Egress{Default: schema.ModeBlock, Rules: []schema.EgressRule{
		rule("*.supabase.co", schema.ModeAllow),
		rule(siblingHost, schema.ModeAllow),
		rule(prodHost, schema.ModeCapture, paths("/auth")),
	}}, supabaseScope(t))

	d := eng.Evaluate(https(siblingHost))
	require.Equal(t, schema.ModeAllow, d.Mode)
	require.Equal(t, siblingHost, d.RuleHost)
	require.False(t, d.ScopeDecided())

	// An exact rule decides only what it matches. Production's host is named
	// for /auth, so a request under /auth is the rule's and any other request
	// to production is still another project's.
	d = eng.Evaluate(Request{Host: prodHost, TLS: true, Method: "POST", Path: "/auth/v1/token"})
	require.Equal(t, schema.ModeCapture, d.Mode)
	require.False(t, d.ScopeDecided())

	d = eng.Evaluate(https(prodHost))
	require.Equal(t, schema.ModeBlock, d.Mode)
	require.True(t, d.ScopeDecided())

	// A different sibling, covered by nothing but the wildcard.
	d = eng.Evaluate(https("otherotherotherother.supabase.co"))
	require.Equal(t, schema.ModeBlock, d.Mode)

	// And an exact rule for the environment's own host is honoured as well,
	// in whatever mode it names.
	eng = scoped(t, &schema.Egress{Default: schema.ModeBlock, Rules: []schema.EgressRule{
		rule(ownHost, schema.ModeBlock),
	}}, supabaseScope(t))
	d = eng.Evaluate(https(ownHost))
	require.Equal(t, schema.ModeBlock, d.Mode)
	require.False(t, d.ScopeDecided())
}

func TestAScope_SaysWhatWasRefusedAndWhatWouldOpenIt(t *testing.T) {
	t.Parallel()
	eng := scoped(t, &schema.Egress{Default: schema.ModeBlock, Rules: []schema.EgressRule{
		rule("*.supabase.co", schema.ModeAllow)}}, supabaseScope(t))

	d := eng.Evaluate(https(siblingHost))
	reason := d.Reason()
	require.Contains(t, reason, siblingHost+" is another Supabase project, not this environment's own")
	require.Contains(t, reason, ownHost, "the refusal does not say which project IS the environment's own")
	// The rule that would have let it out is named, both in the sentence and
	// on the decision, so a refusal header and af net log show it.
	require.Equal(t, "*.supabase.co", d.RuleHost)
	require.Contains(t, reason, "The rule for *.supabase.co would have decided allow")
	require.Contains(t, reason, "Write a rule naming "+siblingHost+" exactly")
	require.NotContains(t, reason, "—")
	require.NotContains(t, reason, "--")

	// Production is named for what it is. "Another project" is true of it and
	// is not the word that makes somebody stop.
	reason = eng.Evaluate(https(prodHost)).Reason()
	require.Contains(t, reason, prodHost+" is the Supabase project this environment was branched from")
	require.Contains(t, reason, "production")

	// Under a default of allow there is no rule to name, and the sentence
	// says the default does not open it either.
	eng = scoped(t, &schema.Egress{Default: schema.ModeAllow}, supabaseScope(t))
	d = eng.Evaluate(https(siblingHost))
	require.Empty(t, d.RuleHost)
	require.Contains(t, d.Reason(), "The default of allow does not open another Supabase project either")
}

// A scope must change nothing about a host that is not the platform's. Every
// decision for such a host is compared, field for field, against an engine
// compiled without the scope.
func TestAScope_LeavesEveryOtherHostExactlyAsItWas(t *testing.T) {
	t.Parallel()
	egress := &schema.Egress{Default: schema.ModeAllow, Rules: []schema.EgressRule{
		rule("*", schema.ModeCapture, methods("POST")),
		rule("*.example.com", schema.ModeAllow),
		rule("api.stripe.com", schema.ModeSandbox, paths("/v1"), func(r *schema.EgressRule) {
			r.Credential = "STRIPE_KEY"
			r.Note = "the sandbox"
		}),
		rule("*.supabase.co", schema.ModeAllow),
		rule("10.0.0.1", schema.ModeBlock),
	}}
	plain, err := New(egress)
	require.NoError(t, err)
	withScope := scoped(t, egress, supabaseScope(t))

	for _, host := range []string{
		"api.stripe.com", "www.example.com", "example.com", "10.0.0.1", "unknown.invalid",
		// The apex is the platform's website and not a project.
		"supabase.co", "supabase.in",
		// Hosts that only look like the platform's domain. Each of these was a
		// way to be wrongly refused, or with the test the other way round,
		// wrongly confined.
		"notsupabase.co", "evil-supabase.co", prodRef + ".supabase.co.evil.example",
	} {
		for _, req := range []Request{
			https(host),
			{Host: host, TLS: true, Method: "POST", Path: "/v1/charges"},
			{Host: host, Method: "GET", Path: "/"},
		} {
			want, wantChain := plain.Explain(req)
			got, gotChain := withScope.Explain(req)
			require.False(t, got.ScopeDecided(), "%s was decided by the scope", req)
			require.Equal(t, want.Mode, got.Mode, req.String())
			require.Equal(t, want.RuleHost, got.RuleHost, req.String())
			require.Equal(t, want.Credential, got.Credential, req.String())
			require.Equal(t, want.Reason(), got.Reason(), req.String())
			require.Equal(t, wantChain, gotChain, req.String())
		}
	}
	require.Equal(t, plain.Rules(), withScope.Rules())
	require.Equal(t, plain.InspectsAnyHost(), withScope.InspectsAnyHost())
}

// The regression guard for every provider that is not a shared platform: no
// scope, and the wildcard means what it always meant.
func TestWithoutAScope_APlatformWildcardStillReachesEveryProject(t *testing.T) {
	t.Parallel()
	egress := &schema.Egress{Default: schema.ModeBlock, Rules: []schema.EgressRule{
		rule("*.supabase.co", schema.ModeAllow)}}
	for name, eng := range map[string]*Engine{
		"New":                 engine(t, schema.ModeBlock, egress.Rules...),
		"NewScoped with none": scoped(t, egress),
	} {
		d := eng.Evaluate(https(prodHost))
		require.Equal(t, schema.ModeAllow, d.Mode, name)
		require.False(t, d.ScopeDecided(), name)
		require.Empty(t, eng.Scopes(), name)
	}
}

// Production's connection pooler is not under the domain production's project
// is. It is under supabase.com, on a host every project in the region shares,
// where the project is chosen by the user name inside the connection. The
// first scope covered supabase.co and supabase.in and so said nothing about
// it. No host there is ever the environment's own, so each is refused unless
// a rule names it exactly.
func TestAScope_RefusesAHostEveryProjectShares(t *testing.T) {
	t.Parallel()
	pooler := "aws-0-us-east-1.pooler.supabase.com"
	for name, egress := range map[string]*schema.Egress{
		"no rule":             {Default: schema.ModeBlock},
		"a default of allow":  {Default: schema.ModeAllow},
		"a wildcard for it":   {Default: schema.ModeBlock, Rules: []schema.EgressRule{rule("*.supabase.com", schema.ModeAllow)}},
		"a wildcard for pool": {Default: schema.ModeBlock, Rules: []schema.EgressRule{rule("*.pooler.supabase.com", schema.ModeAllow)}},
		"a rule for all":      {Default: schema.ModeBlock, Rules: []schema.EgressRule{rule("*", schema.ModeAllow)}},
	} {
		eng := scoped(t, egress, supabaseScope(t))
		for _, host := range []string{pooler, "api.supabase.com", "x.y.supabase.com"} {
			d := eng.Evaluate(https(host))
			require.Equal(t, schema.ModeBlock, d.Mode, "%s: %s", name, host)
			require.True(t, d.ScopeDecided())
			require.Contains(t, d.Reason(), "a Supabase host that every project shares, production's included")
			require.NotContains(t, d.Reason(), "another Supabase project")
		}
		// The apex is the website and is not under the domain.
		require.False(t, eng.Evaluate(https("supabase.com")).ScopeDecided(), name)
	}

	// Naming the host exactly is the one way to open it.
	eng := scoped(t, &schema.Egress{Default: schema.ModeBlock, Rules: []schema.EgressRule{
		rule("api.supabase.com", schema.ModeAllow)}}, supabaseScope(t))
	require.Equal(t, schema.ModeAllow, eng.Evaluate(https("api.supabase.com")).Mode)
	require.Equal(t, schema.ModeBlock, eng.Evaluate(https(pooler)).Mode)

	// It is never one of the environment's own hosts, and a manifest knows it
	// without an environment.
	require.NotContains(t, strings.Join(supabaseScope(t).Hosts, " "), "supabase.com")
	require.True(t, eng.Confined(pooler))
	require.True(t, eng.Confined(ownHost))
	require.True(t, eng.Confined(strings.ToUpper(prodHost)+"."))
	require.False(t, eng.Confined("api.stripe.com"))
	require.True(t, eng.Confines("*.supabase.com"))
	m := &schema.Manifest{Database: &schema.Database{Provider: schema.DBSupabase}}
	fromManifest, err := NewForManifest(m)
	require.NoError(t, err)
	require.Equal(t, schema.ModeBlock, fromManifest.Evaluate(https(pooler)).Mode)
	require.Contains(t, ManifestScopes(m)[0].Describe(), "A host under *.supabase.com is shared by every project")
	plain, err := New(nil)
	require.NoError(t, err)
	require.False(t, plain.Confined(pooler))
}

// An address has no name for a scope to read. It is decided by the rules and
// the default, and the default a manifest may set is block, so an application
// that goes round a name by using the address behind it is refused unless
// somebody wrote that address into a rule.
func TestAScope_ABareAddressFallsToTheDefault(t *testing.T) {
	t.Parallel()
	eng := scoped(t, &schema.Egress{Default: schema.ModeBlock, Rules: []schema.EgressRule{
		rule("*.supabase.co", schema.ModeAllow)}}, supabaseScope(t))
	for _, host := range []string{"104.18.38.10", "2606:4700::6812:260a"} {
		d := eng.Evaluate(https(host))
		require.Equal(t, schema.ModeBlock, d.Mode, host)
		require.False(t, d.ScopeDecided(), host)
	}
}

func TestManifestScopes_OnlyASharedPlatformHasOne(t *testing.T) {
	t.Parallel()
	require.Nil(t, ManifestScopes(nil))
	require.Nil(t, ManifestScopes(&schema.Manifest{}))
	for _, p := range []schema.DBProvider{
		schema.DBDocker, schema.DBNeon, schema.DBProvider("acmedb"), "",
	} {
		require.Nil(t, ManifestScopes(&schema.Manifest{Database: &schema.Database{Provider: p}}),
			"%q is not a platform that keeps every customer under one domain", p)
	}

	scopes := ManifestScopes(&schema.Manifest{
		Database: &schema.Database{Provider: schema.DBSupabase, Project: prodRef}})
	require.Len(t, scopes, 1)
	require.Equal(t, "Supabase", scopes[0].Platform)
	require.Equal(t, []string{".supabase.co", ".supabase.in"}, scopes[0].Suffixes)
	require.Empty(t, scopes[0].Hosts, "a manifest cannot know the project an environment will be given")
	require.Contains(t, scopes[0].Origin, prodHost)
}

// What af net explain and the MCP tool are built from. With no environment
// running the environment's own project is not known, so every project host is
// refused, production is named, and nothing is ever reported as allowed that
// the sidecar would refuse.
func TestNewForManifest_AgreesWithTheSidecarAboutAnotherProject(t *testing.T) {
	t.Parallel()
	m := &schema.Manifest{
		Database: &schema.Database{Provider: schema.DBSupabase, Project: prodRef},
		Egress: &schema.Egress{Default: schema.ModeBlock, Rules: []schema.EgressRule{
			rule("*.supabase.co", schema.ModeAllow), rule("api.stripe.com", schema.ModeAllow)}},
	}
	fromManifest, err := NewForManifest(m)
	require.NoError(t, err)
	sidecar := scoped(t, m.Egress, supabaseScope(t))

	for _, host := range []string{prodHost, siblingHost, "db." + prodRef + ".supabase.co", "api.stripe.com", "example.com"} {
		a, b := fromManifest.Evaluate(https(host)), sidecar.Evaluate(https(host))
		require.Equal(t, b.Mode, a.Mode, "the manifest's answer for %s is not the sidecar's", host)
		require.Equal(t, b.Allowed(), a.Allowed(), host)
	}

	d, chain := fromManifest.Explain(https(prodHost))
	require.Equal(t, schema.ModeBlock, d.Mode)
	require.True(t, d.ScopeDecided())
	require.Contains(t, d.Reason(), "production")
	// The wildcard matched and is shown, and it did not decide.
	require.Len(t, chain, 1)
	require.Equal(t, "*.supabase.co", chain[0].Rule.Host)

	// A project that is not production's: refused, and the sentence says why
	// a manifest cannot do better than that.
	reason := fromManifest.Evaluate(https(siblingHost)).Reason()
	require.Contains(t, reason, "an environment reaches only its own Supabase project")
	require.Contains(t, reason, "From the manifest alone")

	// A manifest whose database is not on a shared platform compiles to
	// exactly what New gives it.
	m.Database.Provider = schema.DBDocker
	plain, err := NewForManifest(m)
	require.NoError(t, err)
	require.Equal(t, schema.ModeAllow, plain.Evaluate(https(prodHost)).Mode)

	none, err := NewForManifest(nil)
	require.NoError(t, err)
	require.Equal(t, schema.ModeBlock, none.Evaluate(https("example.com")).Mode)
}

func TestNewScoped_RefusesAScopeItCannotCompile(t *testing.T) {
	t.Parallel()
	for name, sc := range map[string]Scope{
		"no platform":         {Suffixes: []string{".supabase.co"}},
		"no domain":           {Platform: "Supabase"},
		"no leading dot":      {Platform: "Supabase", Suffixes: []string{"supabase.co"}},
		"a bare dot":          {Platform: "Supabase", Suffixes: []string{"."}},
		"a wildcard":          {Platform: "Supabase", Suffixes: []string{".*.co"}},
		"an empty suffix":     {Platform: "Supabase", Suffixes: []string{""}},
		"a suffix with a url": {Platform: "Supabase", Suffixes: []string{".supabase.co/x"}},
	} {
		_, err := NewScoped(nil, []Scope{sc})
		require.Error(t, err, name)
	}
}

func TestEngine_ConfinesOnlyThePlatformsOwnWildcard(t *testing.T) {
	t.Parallel()
	eng := scoped(t, nil, supabaseScope(t))
	require.True(t, eng.Confines("*.supabase.co"))
	require.True(t, eng.Confines("*.Supabase.IN"))
	for _, host := range []string{"*", "*.co", "*.example.com", ownHost, "supabase.co", ""} {
		require.False(t, eng.Confines(host), host)
	}
	plain, err := New(nil)
	require.NoError(t, err)
	require.False(t, plain.Confines("*.supabase.co"))
}

func TestScope_DescribeNamesTheDomainsAndProduction(t *testing.T) {
	t.Parallel()
	text := ManifestScopes(&schema.Manifest{
		Database: &schema.Database{Provider: schema.DBSupabase, Project: prodRef}})[0].Describe()
	require.Contains(t, text, "*.supabase.co or *.supabase.in")
	require.Contains(t, text, prodHost+" is the project environments are branched from")
	require.NotContains(t, text, "—")
	require.NotContains(t, text, "--")

	text = supabaseScope(t).Describe()
	require.Contains(t, text, "which is "+ownHost)
}

// The sidecar reads its scopes from a file the runtime writes from
// provider.HostScope, and compiles them as Scope. The two are declared apart
// because the sidecar image is built from a fixed list of files, so this is
// what stops a field being added to one and silently dropped by the other.
func TestAHostScopeReachesTheSidecarIntact(t *testing.T) {
	t.Parallel()
	written := provider.HostScope{
		Platform: "Supabase", Hosts: []string{ownHost},
		Suffixes: []string{".supabase.co"}, Shared: []string{".supabase.com"}, Origin: []string{prodHost},
	}
	raw, err := json.Marshal(written)
	require.NoError(t, err)

	var read Scope
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	require.NoError(t, dec.Decode(&read), "the sidecar's type is missing a field the runtime writes")
	require.Equal(t, Scope{
		Platform: written.Platform, Hosts: written.Hosts,
		Suffixes: written.Suffixes, Shared: written.Shared, Origin: written.Origin,
	}, read)

	// And the other direction, so a field added to the engine's type is one
	// the provider's type can carry.
	raw, err = json.Marshal(read)
	require.NoError(t, err)
	var back provider.HostScope
	dec = json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	require.NoError(t, dec.Decode(&back))
	require.Equal(t, written, back)
}

func TestEvaluate_DoesNotAllocateUnderAScope(t *testing.T) {
	// Not parallel: AllocsPerRun measures the whole process.
	eng := scoped(t, &schema.Egress{Default: schema.ModeAllow, Rules: []schema.EgressRule{
		rule("*", schema.ModeAllow), rule("*.supabase.co", schema.ModeAllow),
	}}, supabaseScope(t))
	for _, host := range []string{ownHost, prodHost, "api.stripe.com"} {
		req := https(host)
		got := testing.AllocsPerRun(200, func() { _ = eng.Evaluate(req) })
		require.Zero(t, got, "Evaluate allocated %v times per call for %s", got, host)
	}
}
