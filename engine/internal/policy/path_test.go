package policy

import (
	"math/rand"
	"net/url"
	"path"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func pathEngine(t testing.TB, rules ...schema.EgressRule) *Engine {
	t.Helper()
	for i := range rules {
		rules[i].Host = "api.test"
	}
	e, err := New(&schema.Egress{Default: schema.ModeBlock, Rules: rules})
	require.NoError(t, err)
	return e
}

func asked(p string) Request { return Request{Host: "api.test", Path: p, TLS: true} }

func TestAnOrdinaryPathIsReadOnce(t *testing.T) {
	for _, p := range []string{"/", "/v1/charges", "/v1/charges/", "/.well-known/x", "/a/..b/c", "/a/...", "/a.b", "*", ""} {
		require.True(t, ordinaryPath(p), p)
	}
	for _, p := range []string{"//", "/a//b", "/.", "/a/.", "/a/..", "/../a", "/a/./b", "/a%20b", "/a;b", `/a\b`} {
		require.False(t, ordinaryPath(p), p)
	}
	require.Equal(t, "/v1/charges", plainPath(`/x/%252e%252e;q/v1\charges;a%2Fb`))
}

// Every pair of modes, whichever of the two is the rule for the path.
func TestAPathUnderTwoRulesIsRefused(t *testing.T) {
	modes := []schema.Mode{schema.ModeBlock, schema.ModeMock, schema.ModeCapture, schema.ModeSynth, schema.ModeSandbox, schema.ModeAllow}
	for _, host := range modes {
		for _, path := range modes {
			e := pathEngine(t, schema.EgressRule{Mode: host}, schema.EgressRule{Mode: path, Paths: []string{"/v1"}})
			for _, p := range []string{"//v1", "/v1/../x"} {
				d := e.Evaluate(asked(p))
				require.Equal(t, schema.ModeBlock, d.Mode, "%s %s %s", host, path, p)
				require.Equal(t, "api.test", d.RuleHost, "a refusal here is not a host nobody mentioned")
				both := host == schema.ModeBlock && path == schema.ModeBlock
				require.Equal(t, !both, d.unclear != nil, "two rules that both refuse need no other words")
			}
			require.Equal(t, path, e.Evaluate(asked("/v1/a//b;c/../%2561")).Mode, "every reading is under the path")
		}
	}
	// The same mode twice, with settings that differ.
	e := pathEngine(t, schema.EgressRule{Mode: schema.ModeSandbox, RateLimit: "1/s", Credential: "A"},
		schema.EgressRule{Mode: schema.ModeSandbox, RateLimit: "100/s", Credential: "B", Paths: []string{"/v1/bulk"}})
	require.Equal(t, schema.ModeBlock, e.Evaluate(asked("/v1/bulk/../charges")).Mode)
	// The default is a rule like any other here.
	e = pathEngine(t, schema.EgressRule{Mode: schema.ModeAllow, Paths: []string{"/public"}})
	d := e.Evaluate(asked("/public/../private"))
	require.Equal(t, "api.test", d.RuleHost)
	require.Contains(t, d.Reason(), "the default (block)")
	// Also when the reading that comes first falls to the default.
	d = e.Evaluate(asked("/x/../public"))
	require.Equal(t, schema.ModeBlock, d.Mode)
	require.Equal(t, "api.test", d.RuleHost)
	require.True(t, d.Matched())
}

// A rule may name an unusual path on purpose, such as a storage key, and may name an
// ordinary one encoded.
func TestARuleForAnUnusualPathStillMatchesIt(t *testing.T) {
	e := pathEngine(t, schema.EgressRule{Mode: schema.ModeAllow, Paths: []string{"/bucket//key", "/a;b", "/my%20files", "/group%2Fproject"}})
	for _, p := range []string{
		"/bucket//key", "/bucket//key/1", "/a;b", "/my%20files", "/my files/1", "/group%2Fproject/x", "/group/project",
	} {
		require.Equal(t, schema.ModeAllow, e.Evaluate(asked(p)).Mode, p)
	}
	for _, p := range []string{"/bucket/key", "/bucket/key/%41", "/a", "/a/%41", "/a/x;y", "/bucket/./key"} {
		require.Equal(t, schema.ModeBlock, e.Evaluate(asked(p)).Mode, "nobody wrote %s", p)
	}

	e = pathEngine(t, schema.EgressRule{Mode: schema.ModeAllow},
		schema.EgressRule{Mode: schema.ModeBlock, Paths: []string{"/v1/%63harges"}})
	require.Equal(t, schema.ModeBlock, e.Evaluate(asked("/v1/charges")).Mode)
}

// Many services ignore letter case and many do not, so a difference in case never opens
// anything, and never closes what a rule for that very path opened.
func TestLetterCaseOpensNothingAndClosesOnlyForAStricterRule(t *testing.T) {
	allow, block := schema.EgressRule{Mode: schema.ModeAllow}, schema.EgressRule{Mode: schema.ModeBlock, Paths: []string{"/v1/charges"}}
	e := pathEngine(t, allow, block)
	for _, p := range []string{"/V1/charges", "/v1/Charges/ch_1", "/v1/%43harges", "//V1/charges", "/v1//Charges"} {
		require.Equal(t, schema.ModeBlock, e.Evaluate(asked(p)).Mode, p)
	}
	require.Contains(t, e.Evaluate(asked("/V1/charges")).Reason(),
		"The path /V1/charges differs only in letter case from /v1/charges, which the rule for api.test sets to block.")
	for _, p := range []string{"/V1/customers", "/v1/Chargesheet", "/Data//Key"} {
		require.Equal(t, schema.ModeAllow, e.Evaluate(asked(p)).Mode, p)
	}

	// The rule allows /V1 and the client writes /v1: decided by whatever else holds,
	// as if the rule were not there.
	upper := schema.EgressRule{Mode: schema.ModeAllow, RateLimit: "1/s", Paths: []string{"/V1"}}
	require.Equal(t, schema.ModeBlock, pathEngine(t, upper).Evaluate(asked("/v1/x")).Mode)
	require.Contains(t, pathEngine(t, upper).Evaluate(asked("/v1/x")).Reason(), "No rule matches")
	for _, other := range []schema.Mode{schema.ModeAllow, schema.ModeSandbox, schema.ModeMock} {
		d := pathEngine(t, schema.EgressRule{Mode: other}, upper).Evaluate(asked("/v1/x"))
		require.Equal(t, other, d.Mode)
		require.Empty(t, d.RateLimit)
	}

	// Named in both cases on purpose, in either order.
	named := schema.EgressRule{Mode: schema.ModeAllow, Paths: []string{"/V1/charges"}}
	require.Equal(t, schema.ModeAllow, pathEngine(t, block, named).Evaluate(asked("/V1/charges")).Mode)
	require.Equal(t, schema.ModeAllow, pathEngine(t, named, block).Evaluate(asked("/V1/charges")).Mode)
	// A rule for less than that does not name it.
	require.Equal(t, schema.ModeBlock, pathEngine(t, upper, block).Evaluate(asked("/V1/charges")).Mode)

	// The longer unrelated path sorts this rule first. The stricter rule still counts.
	several := schema.EgressRule{Mode: schema.ModeAllow, Paths: []string{"/V1", "/a-long-other-path"}}
	for _, rules := range [][]schema.EgressRule{{several, block}, {block, several}} {
		require.Equal(t, schema.ModeBlock, pathEngine(t, rules...).Evaluate(asked("/V1/charges")).Mode)
		require.Equal(t, schema.ModeAllow, pathEngine(t, rules...).Evaluate(asked("/V1/customers")).Mode)
	}
	several.Paths = append(several.Paths, "/V1/charges")
	require.Equal(t, schema.ModeAllow, pathEngine(t, several, block).Evaluate(asked("/V1/charges")).Mode)
	strict := schema.EgressRule{Mode: schema.ModeBlock, Paths: []string{"/v1/charges", "/a-long-other-path"}}
	require.Equal(t, schema.ModeAllow, pathEngine(t, named, strict).Evaluate(asked("/V1/charges")).Mode)
	require.Equal(t, schema.ModeAllow, pathEngine(t, strict, named).Evaluate(asked("/V1/charges")).Mode)
	get := schema.EgressRule{Mode: schema.ModeBlock, Methods: []string{"GET"}, Paths: []string{"/v1"}}
	require.Equal(t, schema.ModeAllow, pathEngine(t, get, named).Evaluate(asked("/V1/charges")).Mode, "named, though the other ranks higher")

	// Two rules differ from the request in case alone: the longer path counts, and the
	// stricter rule of two as long.
	other := schema.EgressRule{Mode: schema.ModeAllow, Paths: []string{"/V1/chargeS"}}
	require.Equal(t, schema.ModeBlock, pathEngine(t, allow, other, block).Evaluate(asked("/V1/Charges")).Mode)
	require.Equal(t, schema.ModeBlock, pathEngine(t, allow, block, other).Evaluate(asked("/V1/Charges")).Mode)
	other.Paths = []string{"/v1", "/a-long-other-path"}
	require.Equal(t, schema.ModeBlock, pathEngine(t, allow, other, block).Evaluate(asked("/V1/Charges")).Mode)

	// The plain spelling is allowed, because an exact host outranks a wildcard whatever
	// path it names, so another case of it is allowed too.
	wide, err := New(&schema.Egress{Rules: []schema.EgressRule{{Host: "api.test", Mode: schema.ModeAllow, Paths: []string{"/"}},
		{Host: "*.test", Mode: schema.ModeBlock, Paths: []string{"/v1/charges"}}}})
	require.NoError(t, err)
	for _, p := range []string{"/v1/charges", "/V1/charges"} {
		require.Equal(t, schema.ModeAllow, wide.Evaluate(asked(p)).Mode, p)
	}

	// A rule for a storage key with a doubled slash says nothing about the key with one.
	odd := schema.EgressRule{Mode: schema.ModeBlock, Paths: []string{"/bucket//key"}}
	require.Equal(t, schema.ModeAllow, pathEngine(t, allow, odd).Evaluate(asked("/Bucket/Key")).Mode)
	require.Equal(t, schema.ModeBlock, pathEngine(t, allow, odd).Evaluate(asked("/Bucket//Key")).Mode)

	// The default is what the case would otherwise fall to.
	e, err = New(&schema.Egress{Default: schema.ModeAllow, Rules: []schema.EgressRule{
		{Host: "api.test", Mode: schema.ModeBlock, Paths: []string{"/v1"}, Methods: []string{"POST"}}}})
	require.NoError(t, err)
	require.Equal(t, schema.ModeAllow, e.Evaluate(asked("/V1")).Mode, "the rule is for another method")
	post := asked("/V1")
	post.Method = "POST"
	require.Equal(t, schema.ModeBlock, e.Evaluate(post).Mode)
}

func TestLetterCaseCountsForTheEnvironmentsOwnProjectToo(t *testing.T) {
	own := Request{Host: "own.supabase.co", Port: 443, TLS: true, Method: "GET", Path: "/Rest/v1/secrets"}
	scope := []Scope{{Platform: "supabase", Hosts: []string{"own.supabase.co"}, Suffixes: []string{".supabase.co"}}}
	block := schema.EgressRule{Host: "own.supabase.co", Mode: schema.ModeBlock, Paths: []string{"/rest/v1/secrets"}}
	wild := schema.EgressRule{Host: "*.supabase.co", Mode: schema.ModeAllow}
	wildBlock := schema.EgressRule{Host: "*.supabase.co", Mode: schema.ModeBlock, Paths: []string{"/rest/v1/secrets"}}
	for name, c := range map[string]struct {
		rules []schema.EgressRule
		want  schema.Mode
	}{
		"no other rule":               {[]schema.EgressRule{block}, schema.ModeBlock},
		"a wildcard allows it":        {[]schema.EgressRule{wild, block}, schema.ModeBlock},
		"a wildcard blocks it":        {[]schema.EgressRule{{Host: "*.supabase.co", Mode: schema.ModeBlock}, block}, schema.ModeBlock},
		"only a wildcard has a path":  {[]schema.EgressRule{wildBlock}, schema.ModeAllow},
		"a wildcard, and one for all": {[]schema.EgressRule{wild, wildBlock}, schema.ModeAllow},
	} {
		e, err := NewScoped(&schema.Egress{Default: schema.ModeBlock, Rules: c.rules}, scope)
		require.NoError(t, err)
		require.Equal(t, c.want, e.Evaluate(own).Mode, name)
		plain := own
		plain.Path = "/rest/v1/users"
		require.Equal(t, schema.ModeAllow, e.Evaluate(plain).Mode, name)
	}
}

func TestAPathWithTooManyReadingsIsRefused(t *testing.T) {
	e := pathEngine(t, schema.EgressRule{Mode: schema.ModeAllow, Paths: []string{"/v1"}})
	require.Equal(t, schema.ModeAllow, e.Evaluate(asked("/v1/%252541")).Mode)
	d := e.Evaluate(asked("/v1/%25252541"))
	require.Equal(t, schema.ModeBlock, d.Mode)
	require.Contains(t, d.Reason(), "more readings than can be checked")
	readings, complete := pathReadings(`/%255C%25253B;a//%25252e%25252e%253B%253B//%3B%252Fb//%2e%2e\`)
	require.False(t, complete)
	require.Less(t, len(readings), 3*maxPathReadings, "the work one path can ask for has a limit")
}

func TestTheReasonCarriesNothingAPathCannotHold(t *testing.T) {
	e := pathEngine(t, schema.EgressRule{Mode: schema.ModeAllow},
		schema.EgressRule{Mode: schema.ModeBlock, Paths: []string{"/v1"}})
	reason := e.Evaluate(asked("//v1/%250Ax%0A<b>\n`" + strings.Repeat("y", 5000))).Reason()
	require.NotContains(t, reason, "\n")
	require.NotContains(t, reason, "<")
	require.NotContains(t, reason, "`")
	require.Less(t, len(reason), 1000)
}

func TestExplainShowsTheRulesAnUnusualPathFallsUnder(t *testing.T) {
	e := pathEngine(t, schema.EgressRule{Mode: schema.ModeAllow},
		schema.EgressRule{Mode: schema.ModeMock, Paths: []string{"/v1/charges"}})
	d, chain := e.Explain(asked("//v1/charges"))
	require.Equal(t, schema.ModeBlock, d.Mode)
	require.True(t, d.ScopeDecided(), "no rule in the chain decided, so none may be shown as the winner")
	require.Len(t, chain, 2)
	require.Equal(t, schema.ModeMock, chain[0].Rule.Mode)
}

func TestAHostWithoutAPathRuleIsNotTouchedByItsPaths(t *testing.T) {
	e := pathEngine(t, schema.EgressRule{Mode: schema.ModeAllow})
	req := asked("//a/../b%2Fc;d")
	require.Equal(t, schema.ModeAllow, e.Evaluate(req).Mode)
	require.Zero(t, testing.AllocsPerRun(100, func() { e.Evaluate(req) }))

	// Nor by a path that a rule names for another host, or for another port of this one.
	e, err := New(&schema.Egress{Rules: []schema.EgressRule{{Host: "api.test", Mode: schema.ModeAllow},
		{Host: "other.test", Mode: schema.ModeBlock, Paths: []string{"/v1"}},
		{Host: "api.test:8443", Mode: schema.ModeBlock, Paths: []string{"/v1"}}}})
	require.NoError(t, err)
	req = asked("/a/%25252541")
	require.Equal(t, schema.ModeAllow, e.Evaluate(req).Mode)
	req.Port = 8443
	require.Equal(t, schema.ModeBlock, e.Evaluate(req).Mode)
	req.Host, req.Port = "other.test", 443
	require.Equal(t, schema.ModeBlock, e.Evaluate(req).Mode)
}

// How services read a path, written from what each does and sharing nothing with the
// code under test. Each takes the path as it is on the wire and returns what its
// routes, or the service behind it, are matched against.
var services = map[string]func(string) []string{
	// Decodes once, merges slashes, resolves dot segments, and passes on either what
	// came or what it made of it.
	"nginx": func(p string) []string {
		d, err := url.PathUnescape(p)
		if err != nil {
			return nil
		}
		return []string{p, (&url.URL{Path: path.Clean(d)}).EscapedPath()}
	},
	// Matches the path as it came, without regard to letter case, and decodes only the
	// parameters.
	"express": func(p string) []string { return []string{strings.ToLower(strings.TrimSuffix(p, "/"))} },
	// Reads the request line with new URL(path, base), as many handlers in Node do.
	"node url": func(p string) []string {
		if len(p) > 1 && strings.Trim(p[:2], `/\`) == "" {
			p = strings.TrimLeft(p, `/\`)
			p = p[strings.IndexAny(p+"/", `/\`):]
		}
		p = strings.ReplaceAll(p, `\`, "/")
		// Encoded dots are dot segments there, and doubled slashes stay.
		p = regexp.MustCompile("(?i)%2e").ReplaceAllString(p, ".")
		var kept []string
		for _, s := range strings.Split(strings.TrimPrefix(p, "/"), "/") {
			switch {
			case s == ".." && len(kept) > 0:
				kept = kept[:len(kept)-1]
			case s != "." && s != "..":
				kept = append(kept, s)
			}
		}
		return []string{"/" + strings.Join(kept, "/")}
	},
	// Puts the decoded path into an address without encoding it again.
	"careless proxy": func(p string) []string {
		d, err := url.PathUnescape(p)
		if err != nil {
			return nil
		}
		d, _, _ = strings.Cut(d, "?")
		d, _, _ = strings.Cut(d, "#")
		return []string{d}
	},
	// Squeezes slashes, and matches with the path decoded or not.
	"rails": func(p string) []string {
		p = regexp.MustCompile("/+").ReplaceAllString(p, "/")
		if d, err := url.PathUnescape(p); err == nil {
			return []string{p, d}
		}
		return []string{p}
	},
	// Cuts path parameters, decodes, may take a backslash for a slash, then normalises.
	"tomcat": func(p string) []string {
		d, err := url.PathUnescape(regexp.MustCompile(";[^/]*").ReplaceAllString(p, ""))
		if err != nil {
			return nil
		}
		return []string{path.Clean(d), path.Clean(strings.ReplaceAll(d, `\`, "/"))}
	},
}

// reaches reports the service, alone or behind another, that takes a path for one under
// the blocked one.
func reaches(sent, blocked string) string {
	under := func(p string) bool { return p == blocked || strings.HasPrefix(p, blocked+"/") }
	for front, first := range services {
		for _, p := range first(sent) {
			if under(p) {
				return front
			}
			for back, second := range services {
				for _, q := range second(p) {
					if under(q) {
						return front + " in front of " + back
					}
				}
			}
		}
	}
	return ""
}

func holdsAgainstServices(t *testing.T, e *Engine, line string) {
	t.Helper()
	// Parsed and written again as the proxy does it.
	u, err := url.ParseRequestURI(line)
	if err != nil || u.Opaque != "" || u.Host != "" {
		return
	}
	sent := u.EscapedPath()
	d := e.Evaluate(asked(sent))
	if by := reaches(sent, "/v1/charges"); by != "" && d.Mode != schema.ModeBlock {
		t.Fatalf("%q is allowed, and %s takes it for the blocked path", sent, by)
	}
	if ordinaryPath(sent) && (d.Mode == schema.ModeBlock) != (reaches(sent, "/v1/charges") != "") {
		t.Fatalf("the ordinary path %q was not decided by its rule", sent)
	}
}

func FuzzNoServiceIsReachedPastABlockedPath(f *testing.F) {
	for _, s := range []string{
		"//v1/charges", "/v1/./charges", "/x/../v1/charges/1", "/%2e%2e/v1/charges", "/v1/%2563harges",
		`/v1\charges`, "/v1/charges;x", "/v1//../charges", "/v1;a%2Fb/charges", "/v1/public/..;%2Fpublic/charges",
		"/v1/q%252Fw/../%2563harges", "//host/v1/charges", "/%2e//0/v1/charges", "/v1/charges%3Fx", "/V1/Charges", "/v1/customers", "/v1/chargesheet", "/a%25", "/a%20b;c//..",
	} {
		f.Add(s)
	}
	e := pathEngine(f, schema.EgressRule{Mode: schema.ModeAllow},
		schema.EgressRule{Mode: schema.ModeBlock, Paths: []string{"/v1/charges"}})
	f.Fuzz(func(t *testing.T, line string) { holdsAgainstServices(t, e, line) })
}

// The same property over spellings made on purpose, so that every ordinary test run
// covers it. It counts how many reached a service, because a generator that only made
// harmless paths would pass as well.
func TestNoServiceIsReachedPastABlockedPath(t *testing.T) {
	e := pathEngine(t, schema.EgressRule{Mode: schema.ModeAllow},
		schema.EgressRule{Mode: schema.ModeBlock, Paths: []string{"/v1/charges"}})
	r := rand.New(rand.NewSource(1))
	pieces := []string{
		"/", "/", "//", "v1", "v1", "charges", "charges", "public", ".", "..", "/../", "/./", ";", ";a=b", "%2F", "%2f", "%252F",
		"%5C", "%2e", "%2E%2e", "%252e", "%3B", "%253B", "%63harges", "%2563harges", "v%31", "x", "/v1", "/charges", "%25",
		"%3F", "%23", "%253F", "V1", "Charges", "%43harges", "\\\\", "host/",
	}
	reached := 0
	for range 30000 {
		line := "/"
		for range 1 + r.Intn(9) {
			line += pieces[r.Intn(len(pieces))]
		}
		if reaches(line, "/v1/charges") != "" {
			reached++
		}
		holdsAgainstServices(t, e, line)
	}
	require.Greater(t, reached, 100)
}

func BenchmarkEvaluateBesideAPathRule(b *testing.B) {
	e := pathEngine(b, schema.EgressRule{Mode: schema.ModeAllow},
		schema.EgressRule{Mode: schema.ModeBlock, Paths: []string{"/v1/charges"}})
	req := asked("/v1/customers")
	b.ReportAllocs()
	for range b.N {
		e.Evaluate(req)
	}
}

func BenchmarkEvaluateUnusualPath(b *testing.B) {
	e := pathEngine(b, schema.EgressRule{Mode: schema.ModeAllow},
		schema.EgressRule{Mode: schema.ModeBlock, Paths: []string{"/v1/charges"}})
	req := asked("/x/%2e%2e//v1/charges")
	b.ReportAllocs()
	for range b.N {
		e.Evaluate(req)
	}
}

func TestRankUsesTheMatchingPath(t *testing.T) {
	broad := schema.EgressRule{Mode: schema.ModeAllow, Paths: []string{"/v1", "/a-long-other-path"}}
	narrow := schema.EgressRule{Mode: schema.ModeBlock, Paths: []string{"/v1/charges"}}
	tied := schema.EgressRule{Mode: schema.ModeBlock, Paths: []string{"/v1"}}
	veryLong := schema.EgressRule{Mode: schema.ModeAllow, Paths: []string{"/v1", "/" + strings.Repeat("a", 256)}}
	method := schema.EgressRule{Mode: schema.ModeBlock, Methods: []string{"POST"}}
	encoded := schema.EgressRule{Mode: schema.ModeAllow, Paths: []string{"/%761"}}
	for _, tc := range []struct {
		name          string
		first, second schema.EgressRule
		winner        int
		bonus         int
	}{
		{"broad first", broad, narrow, 1, 44},
		{"narrow first", narrow, broad, 0, 44},
		{"tie", tied, broad, 0, 12},
		{"tie reversed", broad, tied, 0, 12},
		{"one encoded path", tied, encoded, 1, 20},
		{"method without a path", veryLong, method, 1, 1024},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rules := []schema.EgressRule{tc.first, tc.second}
			e := pathEngine(t, rules...)
			req := asked("/v1/charges")
			req.Method = "POST"
			d, chain := e.Explain(req)
			require.Equal(t, rules[tc.winner].Mode, d.Mode)
			require.Len(t, chain, 2)
			require.Equal(t, tc.winner, chain[0].Index)
			require.Equal(t, 1<<20+tc.bonus, chain[0].Specificity)
			require.Equal(t, 1<<20+12, chain[1].Specificity)
		})
	}
}
