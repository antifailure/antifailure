package policy

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The control plane renders a policy page and answers "what would happen to
// this request", and it does it in TypeScript because that is what the web
// application is written in. Two implementations of the same decision will
// drift, and the one that drifts is the one nobody is running against real
// traffic: the page will confidently show allow for a request the sidecar
// blocks, and the person reading the page will believe the page.
//
// The fix is not to hope they agree. It is to make the Go implementation emit
// the answers and make the TypeScript one prove it reproduces them, so that a
// change to either side that alters a decision fails a test in both languages.
// This file is the emitter. web/packages/policy/test/vectors.test.ts is the
// consumer, and it reads this exact file.

var updateVectors = flag.Bool("update-vectors", false,
	"rewrite schemas/policy-vectors.json from the current implementation")

// vectorFile is the shared corpus.
type vectorFile struct {
	// Note is addressed to whoever opens the file wondering what it is for.
	Note     string         `json:"note"`
	Policies []vectorPolicy `json:"policies"`
	// Refused are rule hosts every implementation must refuse to compile.
	Refused []vectorRefusal `json:"refused"`
}

// vectorRefusal is one rule host every implementation must refuse to compile.
type vectorRefusal struct {
	Host     string `json:"host"`
	Contains string `json:"contains"`
	// Excludes is a piece of a credential the refusal must not print.
	Excludes string `json:"excludes,omitempty"`
}

type vectorPolicy struct {
	Name     string          `json:"name"`
	Egress   schema.Egress   `json:"egress"`
	Requests []vectorRequest `json:"requests"`
}

type vectorRequest struct {
	Request  vectorReq      `json:"request"`
	Decision vectorDecision `json:"decision"`
	Chain    []vectorMatch  `json:"chain"`
	// Inspects is InspectsHost for the request's host and port. The control
	// plane does not terminate TLS, but it explains which hosts the engine
	// will, and that explanation has to be right.
	Inspects bool `json:"inspects_host"`
}

type vectorReq struct {
	Host   string `json:"host"`
	Port   int    `json:"port,omitempty"`
	Method string `json:"method,omitempty"`
	Path   string `json:"path,omitempty"`
	TLS    bool   `json:"tls,omitempty"`
	String string `json:"string"`
}

type vectorDecision struct {
	Mode        schema.Mode `json:"mode"`
	RuleHost    string      `json:"rule_host,omitempty"`
	RateLimit   string      `json:"rate_limit,omitempty"`
	Credential  string      `json:"credential,omitempty"`
	Fixtures    string      `json:"fixtures,omitempty"`
	WebhookPath string      `json:"webhook_path,omitempty"`
	Emulator    string      `json:"emulator,omitempty"`
	Matched     bool        `json:"matched"`
	Allowed     bool        `json:"allowed"`
	Reason      string      `json:"reason"`
}

type vectorMatch struct {
	Host        string `json:"host"`
	Index       int    `json:"index"`
	Specificity int    `json:"specificity"`
	Why         string `json:"why"`
}

// corpus is chosen so that every branch a reimplementation could get wrong is
// represented at least once, not so that it covers many hosts. Each policy
// names the confusion it exists to catch.
func corpus() []vectorPolicy {
	policies := []vectorPolicy{
		{
			Name:   "empty policy: everything falls to the default",
			Egress: schema.Egress{},
			Requests: []vectorRequest{
				{Request: vectorReq{Host: "api.stripe.com", TLS: true, Path: "/v1/charges"}},
				{Request: vectorReq{Host: "localhost", Port: 3000}},
			},
		},
		{
			Name: "specificity, not order: an exact host beats a wildcard written after it",
			Egress: schema.Egress{
				Default: schema.ModeBlock,
				Rules: []schema.EgressRule{
					{Host: "*.example.com", Mode: schema.ModeBlock,
						Note: "Everything under the domain is refused."},
					{Host: "api.example.com", Mode: schema.ModeAllow},
					{Host: "*", Mode: schema.ModeBlock},
				},
			},
			Requests: []vectorRequest{
				{Request: vectorReq{Host: "api.example.com", TLS: true, Path: "/v1/things"}},
				{Request: vectorReq{Host: "cdn.example.com", TLS: true}},
				// The wildcard must cover at least one label, so the apex
				// falls through to the match-all rule.
				{Request: vectorReq{Host: "example.com", TLS: true}},
				// A trailing dot is the same name.
				{Request: vectorReq{Host: "API.Example.com.", TLS: true}},
				{Request: vectorReq{Host: "elsewhere.test", TLS: true}},
			},
		},
		{
			Name: "a longer wildcard suffix beats a shorter one",
			Egress: schema.Egress{
				Default: schema.ModeBlock,
				Rules: []schema.EgressRule{
					{Host: "*.example.com", Mode: schema.ModeBlock},
					{Host: "*.api.example.com", Mode: schema.ModeAllow},
				},
			},
			Requests: []vectorRequest{
				{Request: vectorReq{Host: "eu.api.example.com", TLS: true}},
				{Request: vectorReq{Host: "www.example.com", TLS: true}},
			},
		},
		{
			Name: "a star in the middle names one service across every region",
			Egress: schema.Egress{
				Default: schema.ModeBlock,
				Rules: []schema.EgressRule{
					{Host: "*.amazonaws.com", Mode: schema.ModeBlock,
						Note: "The cloud is refused unless a rule names the service."},
					{Host: "email.*.amazonaws.com", Mode: schema.ModeCapture,
						Note: "Mail is captured into the inbox."},
					{Host: "*.s3.*.amazonaws.com", Mode: schema.ModeBlock,
						Note: "An object write lands in the real bucket."},
				},
			},
			Requests: []vectorRequest{
				// The star covers exactly one label.
				{Request: vectorReq{Host: "email.us-east-1.amazonaws.com", TLS: true, Path: "/"}},
				// Neither too few labels nor too many.
				{Request: vectorReq{Host: "email.amazonaws.com", TLS: true}},
				{Request: vectorReq{Host: "email.us.east.amazonaws.com", TLS: true}},
				// A different service under the same domain is the wildcard's.
				{Request: vectorReq{Host: "s3.us-east-1.amazonaws.com", TLS: true, Path: "/b/k"}},
				// The leading star still covers one label or more.
				{Request: vectorReq{Host: "bucket.s3.us-east-1.amazonaws.com", TLS: true, Path: "/k"}},
				{Request: vectorReq{Host: "a.b.s3.eu-west-1.amazonaws.com", TLS: true, Path: "/k"}},
				// Case and a trailing dot are the same name here too.
				{Request: vectorReq{Host: "EMAIL.EU-WEST-2.amazonaws.com.", TLS: true}},
			},
		},
		{
			Name: "path boundaries: /admin does not cover /administrator",
			Egress: schema.Egress{
				Default: schema.ModeBlock,
				Rules: []schema.EgressRule{
					{Host: "app.test", Mode: schema.ModeBlock},
					{Host: "app.test", Mode: schema.ModeAllow, Paths: []string{"/admin"}},
					{Host: "app.test", Mode: schema.ModeCapture, Paths: []string{"/admin/mail"}},
				},
			},
			Requests: []vectorRequest{
				{Request: vectorReq{Host: "app.test", Path: "/admin"}},
				{Request: vectorReq{Host: "app.test", Path: "/admin/"}},
				{Request: vectorReq{Host: "app.test", Path: "/admin/users"}},
				{Request: vectorReq{Host: "app.test", Path: "/admin/mail/send"}},
				{Request: vectorReq{Host: "app.test", Path: "/administrator"}},
				{Request: vectorReq{Host: "app.test", Path: "/"}},
				// No path at all normalizes to "/".
				{Request: vectorReq{Host: "app.test"}},
			},
		},
		{
			// Both languages have to read an unusual path the same way, or the
			// page shows allow for a request the sidecar refuses.
			Name: "a path that can be read under two rules is refused",
			Egress: schema.Egress{
				Default: schema.ModeBlock,
				Rules: []schema.EgressRule{
					{Host: "app.test", Mode: schema.ModeAllow},
					{Host: "app.test", Mode: schema.ModeBlock, Paths: []string{"/v1/charges"}},
					{Host: "app.test", Mode: schema.ModeMock, Fixtures: "fixtures/mail", Paths: []string{"/v1/mail"}},
					{Host: "open.test", Mode: schema.ModeAllow, Paths: []string{"/public", "/bucket//key", "/my%20files", "/a;b"}},
					{Host: "tie.test", Mode: schema.ModeSandbox, RateLimit: "1/s", Credential: "A"},
					{Host: "tie.test", Mode: schema.ModeSandbox, RateLimit: "100/s", Credential: "B", Paths: []string{"/v1/bulk"}},
					{Host: "rank.test", Mode: schema.ModeAllow, Paths: []string{"/V1", "/a-long-other-path"}},
					{Host: "rank.test", Mode: schema.ModeBlock, Paths: []string{"/v1/charges"}},
					{Host: "*.wide.test", Mode: schema.ModeBlock, Paths: []string{"/v1/charges"}},
					{Host: "a.wide.test", Mode: schema.ModeAllow, Paths: []string{"/"}},
					{Host: "none.test", Mode: schema.ModeAllow},
					{Host: "rival.test", Mode: schema.ModeAllow, Paths: []string{"/V1", "/a-long%20other-path"}},
					{Host: "rival.test", Mode: schema.ModeBlock, Paths: []string{"/v1/charges"}},
					{Host: "near.test", Mode: schema.ModeBlock, Paths: []string{"/v1/a%20b", "/v1"}},
					{Host: "near.test", Mode: schema.ModeAllow, Paths: []string{"/V1"}},
				},
			},
			Requests: []vectorRequest{
				{Request: vectorReq{Host: "app.test", Path: "//v1/charges"}},
				{Request: vectorReq{Host: "app.test", Path: "/x/../v1/./charges/1"}},
				{Request: vectorReq{Host: "app.test", Path: "/v1/%63harges"}},
				{Request: vectorReq{Host: "app.test", Path: "/x/%252e%252E/v1/charges"}},
				{Request: vectorReq{Host: "app.test", Path: "/v1\\charges"}},
				{Request: vectorReq{Host: "app.test", Path: "/x/..;/v1;a=b/charges;c"}},
				{Request: vectorReq{Host: "app.test", Path: "/v1//../charges"}},
				{Request: vectorReq{Host: "app.test", Path: "/v1//mail"}},
				{Request: vectorReq{Host: "app.test", Path: "/v1//customers"}},
				{Request: vectorReq{Host: "app.test", Path: "/caf%C3%A9/100%"}},
				{Request: vectorReq{Host: "open.test", Path: "/public/../private"}},
				{Request: vectorReq{Host: "open.test", Path: "/public/a%2Fb"}},
				{Request: vectorReq{Host: "open.test", Path: "/bucket//key"}},
				{Request: vectorReq{Host: "open.test", Path: "/bucket/key"}},
				{Request: vectorReq{Host: "app.test", Path: "/v1;a%2Fb/charges"}},
				{Request: vectorReq{Host: "app.test", Path: "/v1/charges;%2F..%2Fpublic"}},
				{Request: vectorReq{Host: "app.test", Path: "/v1/q%252Fw/../%2563harges"}},
				{Request: vectorReq{Host: "app.test", Path: "/v1%2Fcharges"}},
				{Request: vectorReq{Host: "app.test", Path: "/v1/%25252563harges"}},
				{Request: vectorReq{Host: "app.test", Path: "//v1/charges/caf\u00e9 <b>\n"}},
				{Request: vectorReq{Host: "app.test", Path: "/%EF%BB%BF/%FF%C3/x"}},
				{Request: vectorReq{Host: "open.test", Path: "/public/..;%2Fpublic/private"}},
				{Request: vectorReq{Host: "open.test", Path: "/my files/1"}},
				{Request: vectorReq{Host: "open.test", Path: "/my%20files"}},
				{Request: vectorReq{Host: "tie.test", Path: "/v1/bulk/../charges"}},
				{Request: vectorReq{Host: "tie.test", Path: "/v1/bulk//a"}},
				{Request: vectorReq{Host: "tie.test", Path: "/V1/bulk"}},
				{Request: vectorReq{Host: "app.test", Path: "/V1/Charges/1"}},
				{Request: vectorReq{Host: "app.test", Path: "//V1/%43harges"}},
				{Request: vectorReq{Host: "app.test", Path: "/v1/charges%3Fa=b"}},
				{Request: vectorReq{Host: "app.test", Path: "/v1/charges%2523"}},
				{Request: vectorReq{Host: "app.test", Path: "//host/v1/charges"}},
				{Request: vectorReq{Host: "app.test", Path: "/\\host\\v1/charges"}},
				{Request: vectorReq{Host: "app.test", Path: "/v1;%2Fx/charges"}},
				{Request: vectorReq{Host: "open.test", Path: "/Public/x"}},
				{Request: vectorReq{Host: "open.test", Path: "/bucket/key/%41"}},
				{Request: vectorReq{Host: "open.test", Path: "/a/%41"}},
				{Request: vectorReq{Host: "open.test", Path: "/a;b"}},
				{Request: vectorReq{Host: "rank.test", Path: "/V1/charges"}},
				{Request: vectorReq{Host: "rank.test", Path: "/V1/customers"}},
				{Request: vectorReq{Host: "a.wide.test", Path: "/V1/charges"}},
				{Request: vectorReq{Host: "b.wide.test", Path: "/v1//charges"}},
				{Request: vectorReq{Host: "none.test", Path: "/a/%25252541"}},
				{Request: vectorReq{Host: "app.test", Path: "/%2e//0/v1/charges"}},
				{Request: vectorReq{Host: "app.test", Path: "/v1/mail/../Charges"}},
				{Request: vectorReq{Host: "rival.test", Path: "/V1/charges"}},
				{Request: vectorReq{Host: "near.test", Path: "/V1/A%20b"}},
			},
		},
		{
			Name: "methods and ports narrow a rule",
			Egress: schema.Egress{
				Default: schema.ModeBlock,
				Rules: []schema.EgressRule{
					{Host: "api.test", Mode: schema.ModeBlock},
					{Host: "api.test", Mode: schema.ModeAllow, Methods: []string{"get", "HEAD"}},
					{Host: "api.test:8443", Mode: schema.ModeSandbox, Credential: "API_KEY"},
				},
			},
			Requests: []vectorRequest{
				{Request: vectorReq{Host: "api.test", Method: "GET"}},
				{Request: vectorReq{Host: "api.test", Method: "get"}},
				{Request: vectorReq{Host: "api.test", Method: "POST"}},
				{Request: vectorReq{Host: "api.test", Port: 8443, Method: "POST", TLS: true}},
				// An empty method is a GET.
				{Request: vectorReq{Host: "api.test"}},
			},
		},
		{
			Name: "an address rule matches an address and never a name",
			Egress: schema.Egress{
				Default: schema.ModeBlock,
				Rules: []schema.EgressRule{
					{Host: "10.0.0.5", Mode: schema.ModeAllow},
					{Host: "203.0.113.7:9000", Mode: schema.ModeAllow},
				},
			},
			Requests: []vectorRequest{
				{Request: vectorReq{Host: "10.0.0.5"}},
				{Request: vectorReq{Host: "10.0.0.6"}},
				{Request: vectorReq{Host: "203.0.113.7", Port: 9000}},
				{Request: vectorReq{Host: "203.0.113.7", Port: 80}},
			},
		},
		{
			Name: "every mode, so that a reimplementation carries every field",
			Egress: schema.Egress{
				Default: schema.ModeBlock,
				Rules: []schema.EgressRule{
					{Host: "block.test", Mode: schema.ModeBlock,
						Note: "Errors from a preview environment would drown the production feed."},
					{Host: "allow.test", Mode: schema.ModeAllow, RateLimit: "10/s"},
					{Host: "capture.test", Mode: schema.ModeCapture},
					{Host: "mock.test", Mode: schema.ModeMock, Fixtures: "fixtures/mock",
						WebhookPath: "/hooks/mock"},
					{Host: "emulate.test", Mode: schema.ModeEmulate, Emulator: "localstack"},
					{Host: "sandbox.test", Mode: schema.ModeSandbox, Credential: "STRIPE_SECRET_KEY",
						WebhookPath: "/api/webhooks/stripe"},
					{Host: "synth.test", Mode: schema.ModeSynth},
				},
			},
			Requests: []vectorRequest{
				{Request: vectorReq{Host: "block.test", TLS: true}},
				{Request: vectorReq{Host: "allow.test", TLS: true}},
				{Request: vectorReq{Host: "capture.test", TLS: true}},
				{Request: vectorReq{Host: "mock.test", TLS: true}},
				{Request: vectorReq{Host: "emulate.test", TLS: true}},
				{Request: vectorReq{Host: "sandbox.test", TLS: true}},
				{Request: vectorReq{Host: "synth.test", TLS: true}},
			},
		},
		{
			// The shape the emulate mode exists for, and the reason a rule
			// names an emulator rather than an address. Two rules name one
			// LocalStack because virtual hosted addressing and path style
			// addressing are two different hostnames for one service, and a
			// reimplementation that carried the emulator name on only the
			// rule it happened to test would show the wrong answer for the
			// other one.
			Name: "two rules, one emulator: S3 is reached under two different hostnames",
			Egress: schema.Egress{
				Default: schema.ModeBlock,
				Rules: []schema.EgressRule{
					{Host: "*.amazonaws.com", Mode: schema.ModeBlock,
						Note: "The cloud is refused unless a rule names the service."},
					{Host: "s3.*.amazonaws.com", Mode: schema.ModeEmulate, Emulator: "localstack",
						Note: "Path style addressing."},
					{Host: "*.s3.*.amazonaws.com", Mode: schema.ModeEmulate, Emulator: "localstack",
						Note: "Virtual hosted addressing, where the bucket is in the hostname."},
					{Host: "email.*.amazonaws.com", Mode: schema.ModeCapture},
				},
			},
			Requests: []vectorRequest{
				{Request: vectorReq{Host: "s3.us-east-1.amazonaws.com", TLS: true,
					Method: "PUT", Path: "/mybucket/key"}},
				{Request: vectorReq{Host: "mybucket.s3.us-east-1.amazonaws.com", TLS: true,
					Method: "PUT", Path: "/key"}},
				// A different service under the same domain is still refused,
				// so naming an emulator widens nothing beyond its own rules.
				{Request: vectorReq{Host: "sts.us-east-1.amazonaws.com", TLS: true}},
				{Request: vectorReq{Host: "email.us-east-1.amazonaws.com", TLS: true}},
			},
		},
		{
			Name: "a non-blocking default still reports which rule decided",
			Egress: schema.Egress{
				Default: schema.ModeAllow,
				Rules: []schema.EgressRule{
					{Host: "*.ingest.sentry.io", Mode: schema.ModeBlock},
				},
			},
			Requests: []vectorRequest{
				{Request: vectorReq{Host: "o1.ingest.sentry.io", TLS: true}},
				{Request: vectorReq{Host: "anything.else", TLS: true}},
			},
		},
	}
	for _, modes := range [][2]schema.Mode{{schema.ModeAllow, schema.ModeBlock}, {schema.ModeBlock, schema.ModeAllow}} {
		broad := schema.EgressRule{Host: "*.example.com:8443", Methods: []string{"POST"}, Mode: modes[0], Paths: []string{"/v1", "/a-long-other-path"}}
		narrow := schema.EgressRule{Host: broad.Host, Methods: broad.Methods, Mode: modes[1], Paths: []string{"/v1/charges"}}
		for _, rules := range [][]schema.EgressRule{{broad, narrow}, {narrow, broad}} {
			policies = append(policies, vectorPolicy{
				Name:     "matching path decides: " + string(broad.Mode) + " under /v1, first rule names " + rules[0].Paths[0],
				Egress:   schema.Egress{Rules: rules},
				Requests: []vectorRequest{{Request: vectorReq{Host: "api.example.com", Port: 8443, Method: "POST", Path: "/v1/charges", TLS: true}}},
			})
		}
	}
	return policies
}

func buildVectors(t *testing.T) vectorFile {
	t.Helper()
	policies := corpus()
	for pi := range policies {
		p := &policies[pi]
		eng, err := New(&p.Egress)
		if err != nil {
			t.Fatalf("policy %q: %v", p.Name, err)
		}
		for ri := range p.Requests {
			vr := &p.Requests[ri]
			req := Request{
				Host: vr.Request.Host, Port: vr.Request.Port,
				Method: vr.Request.Method, Path: vr.Request.Path, TLS: vr.Request.TLS,
			}
			vr.Request.String = req.String()
			d, chain := eng.Explain(req)
			vr.Decision = vectorDecision{
				Mode: d.Mode, RuleHost: d.RuleHost, RateLimit: d.RateLimit,
				Credential: d.Credential, Fixtures: d.Fixtures, WebhookPath: d.WebhookPath,
				Emulator: d.Emulator,
				Matched:  d.Matched(), Allowed: d.Allowed(), Reason: d.Reason(),
			}
			vr.Chain = make([]vectorMatch, 0, len(chain))
			for _, m := range chain {
				vr.Chain = append(vr.Chain, vectorMatch{
					Host: m.Rule.Host, Index: m.Index, Specificity: m.Specificity, Why: m.Why,
				})
			}
			vr.Inspects = eng.InspectsHost(req.Host, req.Port)
		}
	}
	return vectorFile{
		Note: "Generated by engine/internal/policy/vectors_test.go. " +
			"The engine emits these decisions and every other implementation " +
			"of the policy must reproduce them exactly. Regenerate with " +
			"'go test ./internal/policy -update-vectors'.",
		Policies: policies,
		Refused:  refusals(t),
	}
}

// refusals are the rule hosts every implementation must refuse, each with a
// fragment its refusal must contain and, for a host carrying a credential, a
// piece of that credential the refusal must not print.
//
// The engine is asked about every case before the corpus is written. A case
// the engine compiles, words differently, or refuses by printing the
// credential stops the file from being written rather than writing it wrong.
// The web engine used to keep its own copy of this list, and that copy is how
// the two came to disagree: a host with user information in front of it and a
// port that is not a number were refused here and compiled there.
func refusals(t *testing.T) []vectorRefusal {
	t.Helper()
	cases := []vectorRefusal{
		{Host: "", Contains: "the host is empty"},
		{Host: "*.", Contains: "a wildcard needs a domain after it"},
		{Host: "*.exa*mple.com", Contains: "a star stands for one whole label"},
		{Host: "web-*.example.com", Contains: "a star stands for one whole label"},
		{Host: "api.*com", Contains: "a star stands for one whole label"},
		{Host: "*.*", Contains: "a pattern of stars alone matches every host"},
		{Host: "*.*.*", Contains: "a pattern of stars alone matches every host"},
		{Host: "host:0", Contains: "is not valid"},
		{Host: "host:70000", Contains: "is not valid"},
		// A port that is not a number.
		{Host: "api.stripe.com:anything", Contains: "is not valid"},
		// User information: a password, a user alone, and a token with a port. The
		// credentials are lowercase because both engines lowercase a host before
		// quoting any part of it, and a mixed case Excludes would miss the leak.
		{Host: "deploy:pv3pass@registry.example.com", Contains: "the host carries user information", Excludes: "pv3pass"},
		{Host: "deploy@registry.example.com", Contains: "the host carries user information"},
		{Host: "pv4tok@registry.example.com:443", Contains: "the host carries user information", Excludes: "pv4tok"},
	}
	for _, c := range cases {
		_, err := New(&schema.Egress{Rules: []schema.EgressRule{{Host: c.Host, Mode: schema.ModeAllow}}})
		if err == nil {
			t.Fatalf("the engine compiled %q, and every implementation must refuse it", c.Host)
		}
		if !strings.Contains(err.Error(), c.Contains) {
			t.Fatalf("the refusal of %q is %q, which does not contain %q", c.Host, err, c.Contains)
		}
		if c.Excludes != "" && strings.Contains(err.Error(), c.Excludes) {
			t.Fatalf("the refusal of %q prints %q, a piece of the credential it refuses: %v", c.Host, c.Excludes, err)
		}
	}
	return cases
}

func vectorPath(t *testing.T) string {
	t.Helper()
	// The file is shared with the web workspace, so it lives at the repository
	// root rather than inside either one's tree.
	return filepath.Join("..", "..", "..", "schemas", "policy-vectors.json")
}

func TestPolicyVectorsMatchTheCheckedInFile(t *testing.T) {
	want := buildVectors(t)
	encoded, err := json.MarshalIndent(want, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	encoded = append(encoded, '\n')

	path := vectorPath(t)
	if *updateVectors {
		if err := os.WriteFile(path, encoded, 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %s", path)
		return
	}

	have, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v\n\nRegenerate with: go test ./internal/policy -update-vectors", err)
	}
	if !bytes.Equal(bytes.TrimSpace(have), bytes.TrimSpace(encoded)) {
		t.Errorf("schemas/policy-vectors.json is out of date with the policy engine.\n" +
			"The control plane proves it matches these vectors, so a stale file means\n" +
			"the two implementations are no longer being compared.\n\n" +
			"Regenerate with: go test ./internal/policy -update-vectors")
	}
}

// The corpus is only worth what it covers. If a policy stops exercising a
// mode, the control plane can stop implementing it and nothing fails.
func TestVectorCorpusCoversEveryMode(t *testing.T) {
	vectors := buildVectors(t)
	seen := map[schema.Mode]bool{}
	for _, p := range vectors.Policies {
		for _, r := range p.Requests {
			seen[r.Decision.Mode] = true
		}
	}
	for _, m := range schema.AllModes() {
		if !seen[m] {
			t.Errorf("no vector produces mode %q, so no other implementation is forced to handle it", m)
		}
	}
}
