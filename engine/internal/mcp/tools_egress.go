package mcp

import (
	"context"
	"fmt"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/egress"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/policy"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/pkg/schema"
	"github.com/antifailure/antifailure/engine/pkg/secret"
)

// observeDecisions reads the sidecar's decision log for the bound project.
//
// It returns the log and whether observation was possible at all. The second
// return is the important one: an empty log and an unreachable sidecar look
// identical from the caller's side and mean opposite things, and confusing
// them would report "nothing left the environment" for an environment nobody
// was watching.
type observeDecisions func(ctx context.Context, limit int) (decisions []local.Decision, available bool, err error)

// newInspectEgressTool builds inspect_egress_firewall.
//
// Synchronous. It observes what already happened rather than running an
// experiment, so there is nothing to submit and nothing to poll. Not read only,
// because it brings the copy up to date with the code first.
func newInspectEgressTool(p *Project, observe observeDecisions) *Tool {
	return &Tool{
		Name:  "inspect_egress_firewall",
		Title: "Check which outside calls your app made",
		Description: "Report which outside hosts the app copy may reach, which ones it did " +
			"reach, and whether the network rules (egress in antifailure.yaml) held. For " +
			"each call under a sandbox rule, it says whether your app's own key was " +
			"swapped for a sandbox key or was sent out. Call it after a test run, or when " +
			"an outside call fails. You can also pass requests in probe to learn what the " +
			"rules would do with each. That needs no running app copy and sends nothing. " +
			"The rules come from antifailure.yaml and cannot be changed from here. If the " +
			"log cannot be read, the result is INCONCLUSIVE and the counts are left out. " +
			"If you edited the code, it first rebuilds the services that changed, and it " +
			"is INCONCLUSIVE until the new code has been used.",
		Input: &Schema{
			Type:     "object",
			Required: []string{"project_id"},
			Properties: map[string]*Schema{
				"project_id": projectIDSchema(),
				"probe": {
					Type: "array", MaxItems: 20,
					Description: "Optional. Requests to check against the rules, each with a " +
						"method and a URL. Nothing is sent, and no app copy is needed.",
					Items: &Schema{
						Type:     "object",
						Required: []string{"method", "url"},
						Properties: map[string]*Schema{
							"method": {
								Type: "string", MaxLength: 16, MinLength: 1,
								Pattern:     `[A-Za-z]+`,
								Description: "The HTTP method, such as GET or POST.",
							},
							"url": {
								Type: "string", MaxLength: 2048, MinLength: 1,
								Description: "The URL to check.",
							},
						},
					},
				},
				"observed_limit": {
					Type: "integer", HasMin: true, Minimum: 1, HasMax: true, Maximum: 2000,
					Description: "Optional. How many recent outside calls to read. Default 500.",
				},
			},
		},
		Handler: func(ctx context.Context, _ *Call, args map[string]any) (any, *Fault) {
			if fault := p.checkAssertion(args); fault != nil {
				return nil, fault
			}
			return inspectEgress(ctx, p, observe, args)
		},
	}
}

// egressResult is what inspect_egress_firewall returns.
//
// It is shaped like Result so that a caller reads a verdict, a summary and
// bounded findings in the same order it does everywhere else, with the
// egress specific detail underneath.
type egressResult struct {
	Kind    string  `json:"kind"`
	Verdict Verdict `json:"verdict"`
	Summary string  `json:"summary"`
	// Observed says whether the decision log could be read at all. When it is
	// false every count below is absent rather than zero, because a zero
	// nobody measured is the most dangerous number this tool could print.
	Observed     bool             `json:"observed"`
	Unavailable  string           `json:"unavailable,omitempty"`
	Findings     FindingPage      `json:"findings"`
	Policy       egressPolicyDoc  `json:"declared_policy"`
	Containment  *containmentDoc  `json:"containment,omitempty"`
	Probes       []probeResultDoc `json:"probes,omitempty"`
	Metrics      []Metric         `json:"metrics,omitempty"`
	EvidenceNote string           `json:"evidence_note,omitempty"`
	// Copy says which code the running copy had. Absent when the call used no copy.
	Copy *copyDoc `json:"copy,omitempty"`
}

type egressPolicyDoc struct {
	Default   string          `json:"default"`
	AllowIPv6 bool            `json:"allow_ipv6"`
	Rules     []egressRuleDoc `json:"rules"`
	Total     int             `json:"total_rules"`
	Truncated bool            `json:"truncated"`
	Note      string          `json:"note,omitempty"`
	// Scopes outrank the rules: each confines the environment to its own
	// project of a platform that keeps every customer under one domain.
	Scopes []string `json:"scopes,omitempty"`
}

type egressRuleDoc struct {
	Host       string   `json:"host"`
	Mode       string   `json:"mode"`
	Paths      []string `json:"paths,omitempty"`
	Methods    []string `json:"methods,omitempty"`
	Credential string   `json:"credential,omitempty"`
	RateLimit  string   `json:"rate_limit,omitempty"`
	// Caution is the same sentence af net policy prints under a rule that lets
	// requests out without naming where they go.
	Caution string `json:"caution,omitempty"`
}

type containmentDoc struct {
	Decisions   int `json:"decisions_read"`
	Allowed     int `json:"allowed"`
	Refused     int `json:"refused"`
	Captured    int `json:"captured"`
	Mocked      int `json:"mocked"`
	Sandbox     int `json:"sandbox_calls"`
	Substituted int `json:"credential_substituted"`
	// Unsubstituted is the count this tool exists to report.
	Unsubstituted int `json:"sandbox_credential_not_substituted"`
	// FromPages is how many of those a page in the test browser sent, and Unknown is
	// how many of a page's calls went through a connection nobody read.
	FromPages int `json:"sandbox_credential_sent_by_a_page"`
	Unknown   int `json:"page_calls_credential_unknown"`
	HostOnly  int `json:"decided_on_host_only"`
	// Stream and StreamHosts are the connections nothing looked inside,
	// because they were not HTTP. Reported separately from host_only, which
	// they are always part of, because host_only says a path was not seen and
	// this says one never could be.
	Stream      int       `json:"decided_without_inspection"`
	StreamHosts []string  `json:"hosts_decided_without_inspection,omitempty"`
	RateLimited int       `json:"rate_limited"`
	HeldMs      int64     `json:"rate_limit_held_ms"`
	Hosts       []hostDoc `json:"hosts"`
	HostsTotal  int       `json:"hosts_total"`
	HostsShown  int       `json:"hosts_shown"`
	Truncated   bool      `json:"hosts_truncated"`
	Note        string    `json:"note,omitempty"`
}

type hostDoc struct {
	Host          string   `json:"host"`
	Modes         []string `json:"modes"`
	Requests      int      `json:"requests"`
	Allowed       int      `json:"allowed"`
	Refused       int      `json:"refused"`
	Substituted   int      `json:"credential_substituted,omitempty"`
	Unsubstituted int      `json:"credential_not_substituted,omitempty"`
	Declared      bool     `json:"declared_in_manifest"`
}

type probeResultDoc struct {
	Request    string `json:"request"`
	Mode       string `json:"mode"`
	Allowed    bool   `json:"allowed"`
	Rule       string `json:"rule,omitempty"`
	Reason     string `json:"reason"`
	Credential string `json:"credential,omitempty"`
	// Caution is what af net explain prints under the reason when the rule
	// that decided lets the request out without naming its host. An agent
	// asking whether a Zapier hook is safe to call reads this, and allowed:
	// true alone told it yes.
	Caution string `json:"caution,omitempty"`
	Error   string `json:"error,omitempty"`
}

// maxRulesReported and maxHostsReported bound the two lists that grow with the
// project rather than with the run.
const (
	maxRulesReported = 60
	maxHostsReported = 40
)

func inspectEgress(
	ctx context.Context, p *Project, observe observeDecisions, args map[string]any,
) (any, *Fault) {
	// From the manifest and not from its rules alone, which is what af net
	// explain does and what the sidecar enforces. An agent asking whether the
	// environment can reach production's project on a shared platform was
	// told yes by the rules while the sidecar said no.
	eng, err := policy.NewForManifest(p.Manifest)
	if err != nil {
		// A manifest that validates but will not compile is a defect in the
		// validator, and the safety subsystem is therefore not established.
		return nil, &Fault{
			Code: FaultSafetyUnavailable,
			Detail: "The network rules under egress in antifailure.yaml could not be used, so " +
				"this server cannot say what the app copy may reach.",
			wrapped: err,
		}
	}

	out := egressResult{Kind: "egress_inspection", Policy: describePolicy(eng)}

	probes, fault := runProbes(eng, args)
	if fault != nil {
		return nil, fault
	}
	out.Probes = probes

	limit := 500
	if raw, ok := args["observed_limit"]; ok {
		if n, err := toInt(raw); err == nil {
			limit = n
		}
	}

	ctx, use := withCopyUse(ctx)
	// Asking what the rules would do needs no copy, so it does not rebuild one.
	use.asIs = len(probes) > 0
	decisions, available, obsErr := observe(ctx, limit)
	if fault := notCurrentFault(obsErr); fault != nil {
		return nil, fault
	}
	out.Observed = available
	var findings []report.Finding

	if !available {
		// Fail closed. The tool's central question is about what actually
		// happened, and nothing can answer it right now. Reporting PASS here,
		// or reporting zero requests as though that were a measurement, would
		// be a monitoring failure presented as a clean bill of health.
		out.Verdict = VerdictInconclusive
		out.Unavailable, out.Copy = unavailableReason(obsErr), use.answer()
		out.Summary = "The log of outside calls could not be read, so this says nothing about " +
			"what the app copy reached. The rules below are what antifailure.yaml asks " +
			"for. They do not prove that the rules were applied. " + out.Unavailable
		out.Findings = boundFindings(nil)
		return out, nil
	}

	c := egress.Observe(decisions)
	doc := describeContainment(c)
	out.Containment = &doc

	// Each finding's Where is rebuilt from the hosts themselves rather than
	// cleaned as the joined string the egress package wrote. A host is the
	// application's to choose, and one with a comma in it would split into
	// pieces that each pass as a name.
	summary := egress.Summarise(decisions)
	if f := egress.CredentialFinding(c); f != nil {
		f.Where = safeHostList(summary.UnsubstitutedHosts)
		findings = append(findings, *f)
	}
	// The same surprise detection af ci uses, ranked by the same manifest
	// policy, so the two cannot disagree about what counts as a surprise.
	if f := egress.Finding(summary, p.Gate); f != nil {
		f.Where = safeHostList(summary.Surprises)
		f.Detail += " The base branch was not asked here, so this may be older than the change. af ci compares the two."
		findings = append(findings, *f)
	}
	out.Findings = boundFindings(findings)
	out.Metrics = egressMetrics(c)

	// The verdict is the report package's own counting rule applied to the
	// findings, and every level in them came from the manifest. Nothing here
	// invents a threshold.
	fail, warn := report.Run{Findings: findings}.Counts()
	switch {
	case fail > 0:
		out.Verdict = VerdictFail
	default:
		out.Verdict = VerdictPass
	}
	out.Summary = egressSummary(c, fail, warn, len(decisions))
	out.Verdict, out.Summary, out.Copy = use.settled(ctx, p, out.Verdict, out.Summary)

	if c.Total > 0 {
		out.EvidenceNote = "The app copy has the full log of outside calls. Read it with af " +
			"net log -o json."
	}
	return out, nil
}

// safeHostList writes a list of hosts as one line, for a finding's Where and
// for the summary: each one checked, each named once, and no more of them than
// the list of hosts itself shows.
func safeHostList(hosts []string) string {
	shown, more := safeHosts(hosts, maxHostsReported)
	line := strings.Join(shown, ", ")
	if more > 0 {
		line += fmt.Sprintf(" and %d more", more)
	}
	return line
}

// unavailableReason turns an observation failure into one sentence, without
// letting an engine error string reach the caller verbatim.
func unavailableReason(err error) string {
	if err == nil {
		return "No app copy is running for this branch, so there is no log of outside calls " +
			"yet. Start one with af up."
	}
	return withCause("The app copy's log of outside calls could not be read.", err)
}

func describePolicy(eng *policy.Engine) egressPolicyDoc {
	rules := eng.Rules()
	doc := egressPolicyDoc{
		Default: string(eng.Default()), AllowIPv6: eng.AllowsIPv6(), Total: len(rules),
	}
	for _, sc := range eng.Scopes() {
		doc.Scopes = append(doc.Scopes, sc.Describe())
	}
	shown := rules
	if len(shown) > maxRulesReported {
		shown = shown[:maxRulesReported]
		doc.Truncated = true
		doc.Note = fmt.Sprintf(
			"This project has %d rules and the %d most specific are shown. They are listed in "+
				"the order that decides, so the ones left out are the least specific. Use "+
				"af net policy for the whole list.",
			len(rules), maxRulesReported)
	}
	for _, r := range shown {
		doc.Rules = append(doc.Rules, egressRuleDoc{
			Host: r.Host, Mode: string(r.Mode), Paths: r.Paths, Methods: r.Methods,
			Credential: r.Credential, RateLimit: r.RateLimit,
			Caution: cautionFor(eng, r),
		})
	}
	if doc.Rules == nil {
		doc.Rules = []egressRuleDoc{}
	}
	return doc
}

// cautionFor withholds the wildcard caution from a rule a platform scope
// confines, as af net policy does, so the two say the same thing about it.
func cautionFor(eng *policy.Engine, r schema.EgressRule) string {
	if eng.Confines(r.Host) {
		return ""
	}
	return manifest.EgressCaution(r.Host, r.Mode)
}

func describeContainment(c egress.Containment) containmentDoc {
	doc := containmentDoc{
		Decisions: c.Total, Allowed: c.Allowed, Refused: c.Refused,
		Captured: c.Captured, Mocked: c.Mocked, Sandbox: c.Sandbox,
		Substituted: c.Substituted, Unsubstituted: c.SandboxUnsubstituted,
		FromPages: c.BrowserUnsubstituted, Unknown: c.BrowserUnknown,
		HostOnly: c.HostOnly, Stream: c.Stream,
		RateLimited: c.RateLimited, HeldMs: c.WaitedMs,
		HostsTotal: len(c.Hosts),
	}
	var more int
	doc.StreamHosts, more = safeHosts(c.StreamHosts, maxHostsReported)
	hosts := c.Hosts
	if len(hosts) > maxHostsReported {
		hosts = hosts[:maxHostsReported]
		doc.Truncated = true
		doc.Note = fmt.Sprintf(
			"%d hosts were reached and the %d most notable are shown, worst first: any host "+
				"that got a key which was not swapped comes first, then any that "+
				"antifailure.yaml does not list.", len(c.Hosts), maxHostsReported)
	}
	if more > 0 {
		doc.Note = strings.TrimSpace(doc.Note + fmt.Sprintf(
			" For %d hosts only the name was checked and not the content of the calls. The "+
				"first %d are listed, in name order.", len(c.StreamHosts), len(doc.StreamHosts)))
	}
	for _, h := range hosts {
		doc.Hosts = append(doc.Hosts, hostDoc{
			Host: safeHost(h.Host), Modes: h.Modes, Requests: h.Requests,
			Allowed: h.Allowed, Refused: h.Refused,
			Substituted: h.Substituted, Unsubstituted: h.Unsubstituted,
			Declared: h.Declared,
		})
	}
	doc.HostsShown = len(doc.Hosts)
	if doc.Hosts == nil {
		doc.Hosts = []hostDoc{}
	}
	return doc
}

func egressMetrics(c egress.Containment) []Metric {
	zero := 0.0
	return []Metric{
		{
			Name: "sandbox_credential_not_substituted", Value: float64(c.SandboxUnsubstituted),
			Unit: "requests", Threshold: &zero, Breached: c.SandboxUnsubstituted > 0,
		},
		{Name: "requests_allowed_out", Value: float64(c.Allowed), Unit: "requests"},
		{Name: "requests_refused", Value: float64(c.Refused), Unit: "requests"},
		{Name: "decided_on_host_only", Value: float64(c.HostOnly), Unit: "requests"},
		{Name: "rate_limit_held", Value: float64(c.WaitedMs), Unit: "ms"},
	}
}

func egressSummary(c egress.Containment, fail, warn, read int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Read %d outside calls: %d allowed out, %d refused, %d saved and not "+
		"sent, %d answered by a mock. ",
		read, c.Allowed, c.Refused, c.Captured, c.Mocked)
	switch {
	case c.SandboxUnsubstituted > 0:
		fmt.Fprintf(&b,
			"%d of the %d calls under a sandbox rule left without the key being swapped, so "+
				"the app's own key reached the provider. ",
			c.SandboxUnsubstituted, c.Sandbox)
	case c.Sandbox > 0:
		fmt.Fprintf(&b, "In all %d calls under a sandbox rule the key was swapped for a test "+
			"key on the way out. ",
			c.Sandbox)
	}
	if c.BrowserUnsubstituted > 0 {
		fmt.Fprintf(&b, "%d of those came from a page in the test browser. ", c.BrowserUnsubstituted)
	}
	if c.BrowserUnknown > 0 {
		fmt.Fprintf(&b, "For %d calls that a page made under a sandbox rule, it could not be "+
			"seen whether they carried a key. ", c.BrowserUnknown)
	}
	if c.HostOnly > 0 {
		fmt.Fprintf(&b,
			"%d calls were decided by the host alone, without seeing the path or method. A "+
				"rule that names paths could only partly apply to them. ", c.HostOnly)
	}
	if c.Stream > 0 {
		// Named hosts rather than a count alone, because the count says how
		// much was not inspected and the names say what. A twin whose broker
		// traffic was never read is a twin with a blind spot somebody should
		// be able to point at.
		//
		// The same checked and bounded list the document carries, so the
		// sentence read first cannot repeat a name the list withheld.
		fmt.Fprintf(&b,
			"%d of those were not HTTP: %s were decided by the host name alone, because the "+
				"content of those connections cannot be read. ",
			c.Stream, safeHostList(c.StreamHosts))
	}
	if fail == 0 && warn == 0 {
		b.WriteString("Nothing that the project's policy counts as a problem.")
	} else {
		fmt.Fprintf(&b, "%d findings stop a merge and %d are reported only.", fail, warn)
	}
	return b.String()
}

// runProbes asks the policy about each request the caller named.
//
// A probe that will not parse is reported as a probe with an error rather than
// failing the whole call, because a caller asking about six requests should
// get five answers and one complaint, not nothing.
func runProbes(eng *policy.Engine, args map[string]any) ([]probeResultDoc, *Fault) {
	raw, present := args["probe"]
	if !present {
		return nil, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, fieldFault(FaultInvalidArgument, "probe", "This field must be an array.")
	}
	out := make([]probeResultDoc, 0, len(list))
	for i, item := range list {
		obj, ok := item.(map[string]any)
		if !ok {
			return nil, fieldFault(FaultInvalidArgument, fmt.Sprintf("probe[%d]", i),
				"This element must be an object.")
		}
		method, _ := obj["method"].(string)
		rawURL, _ := obj["url"].(string)

		req, err := policy.ParseRequest(method, rawURL)
		if err != nil {
			// Redacted, because the probe echoed is the one that did not
			// parse, and a URL an agent was given is where a token turns up.
			// The method is echoed only when it is one: in its place is most
			// often the URL, given in the wrong field, and it was echoed whole.
			echo := secret.RedactURL(rawURL)
			if m, mErr := policy.ParseMethod(method, rawURL); mErr == nil {
				echo = m + " " + echo
			}
			out = append(out, probeResultDoc{
				Request: clip(echo, 200),
				Error:   "The rules cannot be checked for this request.",
			})
			continue
		}
		d := eng.Evaluate(req)
		out = append(out, probeResultDoc{
			Request: req.String(), Mode: string(d.Mode), Allowed: d.Allowed(),
			Rule: d.RuleHost, Reason: clip(d.Reason(), 400), Credential: d.Credential,
			Caution: clip(manifest.EgressCaution(d.RuleHost, d.Mode), 400),
		})
	}
	return out, nil
}

// toInt reads a JSON number that validation already bounded.
func toInt(raw any) (int, error) {
	type intish interface{ Int64() (int64, error) }
	n, ok := raw.(intish)
	if !ok {
		return 0, fmt.Errorf("not a number")
	}
	v, err := n.Int64()
	return int(v), err
}
