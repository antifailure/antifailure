package cli

import (
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/policy"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/pkg/schema"
	"github.com/antifailure/antifailure/engine/pkg/secret"
)

// The network commands answer questions about the policy without needing an
// environment to exist. That matters more than it sounds: the moment somebody
// most wants to know why a host is blocked is before they have spent four
// minutes building one, and a question that can only be asked of a running
// system is a question most people never ask.

// PolicyRuleJSON is one rule as af net policy reports it.
type PolicyRuleJSON struct {
	Host        string   `json:"host"`
	Mode        string   `json:"mode"`
	Paths       []string `json:"paths,omitempty"`
	Methods     []string `json:"methods,omitempty"`
	RateLimit   string   `json:"rate_limit,omitempty"`
	Credential  string   `json:"credential,omitempty"`
	Fixtures    string   `json:"fixtures,omitempty"`
	WebhookPath string   `json:"webhook_path,omitempty"`
	Emulator    string   `json:"emulator,omitempty"`
	Note        string   `json:"note,omitempty"`
	// Caution says how far the rule reaches beyond one host, for a rule that
	// lets requests out for real without naming where they go.
	Caution string `json:"caution,omitempty"`
	// Notice says what the rule sends out beyond its host, when the manifest's
	// database makes that worth knowing, such as an exact Supabase host beside
	// a database that is not a Supabase branch.
	Notice string `json:"notice,omitempty"`
}

// PolicyJSON is the machine readable form of af net policy.
type PolicyJSON struct {
	Default   string           `json:"default"`
	AllowIPv6 bool             `json:"allow_ipv6"`
	Rules     []PolicyRuleJSON `json:"rules"`
	// Scopes are what confines an environment to its own project of a
	// platform that keeps every customer under one domain. They outrank the
	// rules, so a reader of the rules alone would take an allow for the whole
	// domain at its word. Absent when the manifest implies none.
	Scopes []PolicyScopeJSON `json:"scopes,omitempty"`
}

// PolicyScopeJSON is one platform scope.
type PolicyScopeJSON struct {
	Platform string   `json:"platform"`
	Domains  []string `json:"domains"`
	// Refused are hosts known to be production's.
	Refused []string `json:"refused,omitempty"`
	Summary string   `json:"summary"`
}

// ExplainMatchJSON is one rule that matched, in the order that decides.
type ExplainMatchJSON struct {
	Host        string `json:"host"`
	Mode        string `json:"mode"`
	Specificity int    `json:"specificity"`
	Why         string `json:"why"`
	Winner      bool   `json:"winner"`
}

// ExplainJSON is the machine readable form of af net explain.
type ExplainJSON struct {
	Request     string `json:"request"`
	Mode        string `json:"mode"`
	Allowed     bool   `json:"allowed"`
	Rule        string `json:"rule,omitempty"`
	Reason      string `json:"reason"`
	RateLimit   string `json:"rate_limit,omitempty"`
	Credential  string `json:"credential,omitempty"`
	Fixtures    string `json:"fixtures,omitempty"`
	WebhookPath string `json:"webhook_path,omitempty"`
	Emulator    string `json:"emulator,omitempty"`
	// Record is true when the rule that decided keeps a copy of each real
	// response for af net record.
	Record bool `json:"record,omitempty"`
	// Caution is the sentence the text form prints under the reason when the
	// rule that decided lets the request out without naming its host. A
	// script reading allowed: true for *.zapier.com is owed the same warning
	// a person is.
	Caution string             `json:"caution,omitempty"`
	Matched []ExplainMatchJSON `json:"matched"`
}

// loadPolicy reads the manifest and compiles its egress section.
func loadPolicy(env *Env) (*schema.Manifest, *policy.Engine, error) {
	path, err := manifest.Find(env.WorkDir)
	if err != nil {
		return nil, nil, err
	}
	m, err := manifest.Load(path)
	if err != nil {
		return nil, nil, err
	}
	// The manifest, not its egress section alone. A database on a shared
	// platform confines the environment to its own project whatever the rules
	// say, and an engine compiled from the rules would explain an allow for a
	// request the sidecar refuses.
	eng, err := policy.NewForManifest(m)
	if err != nil {
		// A manifest that validates but will not compile is a bug in the
		// validator, not in the user's file, so it is reported as one rather
		// than as a configuration error they are supposed to fix.
		return nil, nil, aferrors.Wrap(err, aferrors.AFMAN002, "path", path, "detail", err.Error())
	}
	return m, eng, nil
}

func newNetCommand(env *Env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "net",
		Short: "See which outside hosts the app copy can reach, and why",
		Long: strings.TrimSpace(`
Outside calls are blocked by default. The egress block in antifailure.yaml chooses
what happens to each host. 'af net policy' and 'af net explain' show those rules,
and work without a running app copy.
`),
	}
	cmd.AddCommand(newNetPolicyCommand(env))
	cmd.AddCommand(newNetExplainCommand(env))
	cmd.AddCommand(newNetLogCommand(env))
	cmd.AddCommand(newNetRecordCommand(env))
	return cmd
}

func newNetPolicyCommand(env *Env) *cobra.Command {
	return &cobra.Command{
		Use:   "policy",
		Short: "Show the outside call rules, in the order they apply",
		Long: strings.TrimSpace(`
Prints the most specific rule first. An exact host beats a wildcard, a longer path
beats a shorter one, and a named method beats any method. The order in
antifailure.yaml does not matter.
`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			m, eng, err := loadPolicy(env)
			if err != nil {
				return err
			}
			rules := eng.Rules()

			if env.Out.Format == FormatJSON {
				doc := PolicyJSON{
					Default:   string(eng.Default()),
					AllowIPv6: eng.AllowsIPv6(),
					Rules:     make([]PolicyRuleJSON, 0, len(rules)),
				}
				for _, sc := range eng.Scopes() {
					doc.Scopes = append(doc.Scopes, PolicyScopeJSON{
						Platform: sc.Platform, Domains: sc.Suffixes, Refused: sc.Origin,
						Summary: sc.Describe(),
					})
				}
				for _, r := range rules {
					doc.Rules = append(doc.Rules, PolicyRuleJSON{
						Host: r.Host, Mode: string(r.Mode), Paths: r.Paths,
						Methods: r.Methods, RateLimit: r.RateLimit,
						Credential: r.Credential, Fixtures: r.Fixtures,
						WebhookPath: r.WebhookPath, Emulator: r.Emulator, Note: r.Note,
						Caution: ruleCaution(eng, r), Notice: manifest.EgressNoticeFor(m, r),
					})
				}
				return env.Out.JSON(doc)
			}

			env.Out.Section("Network policy")
			env.Out.Println(env.Out.Wrap(fmt.Sprintf(
				"Everything the app copy sends goes through the gateway. Anything not listed below is %s.",
				modeVerb(eng.Default())), 0))
			if !eng.AllowsIPv6() {
				env.Out.Println(env.Out.Wrap(
					"IPv6 is off, so a host that resolves only to an IPv6 address is refused rather than "+
						"connected to directly, which is the usual way a block on outside calls is got around.", 0))
			}
			// Before the rules and before the empty case, because it holds
			// with no rule at all and outranks every rule there is.
			for _, sc := range eng.Scopes() {
				env.Out.Println(env.Out.Wrap(sc.Describe(), 0))
			}
			env.Out.Println("")

			if len(rules) == 0 {
				// No command to offer. A policy that declares no rules is a
				// policy doing its job, not a thing waiting to be filled in.
				env.Out.Empty("No rules. Every outbound request takes the default.", "", "")
				return nil
			}

			env.Out.Println(env.Out.Wrap(
				"Rules are listed in the order that decides. An exact host beats a wildcard and a "+
					"longer path beats a shorter one, so this is the order they are evaluated in, "+
					"whatever order antifailure.yaml lists them.", 0))
			env.Out.Println("")

			// A block per rule rather than a table. The note is the whole
			// value of this output and notes are sentences, so a column would
			// either truncate them or run past the terminal.
			const gutter = 11
			for _, r := range rules {
				env.Out.Printf("  %s%s\n",
					pad(env.Out.S(styleForMode(r.Mode), string(r.Mode)),
						gutter-2+len(env.Out.S(styleForMode(r.Mode), string(r.Mode)))-len(r.Mode)),
					env.Out.S(StyleBold, r.Host))
				if s := scopeOf(r); s != "" {
					env.Out.Printf("%s%s\n", strings.Repeat(" ", gutter), env.Out.S(StyleDim, s))
				}
				if c := ruleCaution(eng, r); c != "" {
					env.Out.Printf("%s%s\n", strings.Repeat(" ", gutter),
						env.Out.S(StyleWarn, env.Out.Wrap(c, gutter)))
				}
				if n := manifest.EgressNoticeFor(m, r); n != "" {
					env.Out.Printf("%s%s\n", strings.Repeat(" ", gutter),
						env.Out.S(StyleWarn, env.Out.Wrap(n, gutter)))
				}
				if r.Note != "" {
					env.Out.Printf("%s%s\n", strings.Repeat(" ", gutter),
						env.Out.Wrap(r.Note, gutter))
				}
				env.Out.Println("")
			}
			// The example is a host a rule names. It used to be the first rule
			// whatever it was, so a policy whose most specific rule is
			// *.zapier.com offered af net explain GET https://*.zapier.com/,
			// which asks about a host that can never arrive and was answered
			// ALLOW all the same.
			example := ""
			for _, r := range rules {
				if !strings.Contains(r.Host, "*") {
					example = r.Host
					break
				}
			}
			if example == "" {
				env.Out.Hint("Ask about one request with af net explain, giving a method and a URL on a host these rules match.", "")
				return nil
			}
			env.Out.Hint("Ask about one request with", fmt.Sprintf("af net explain GET https://%s/", example))
			return nil
		},
	}
}

// ruleCaution is the caution a policy view prints under a rule that lets
// requests out without naming their host, and nothing for a rule a platform
// scope confines: that rule reaches the environment's own project and no
// other, so the sentence about every host under the domain is not true of it.
func ruleCaution(eng *policy.Engine, r schema.EgressRule) string {
	if eng.Confines(r.Host) {
		return ""
	}
	return manifest.EgressCaution(r.Host, r.Mode)
}

// scopeOf describes what narrows a rule beyond its host, as prose.
//
// A bare "GET" under a host reads as a fragment nobody can interpret. The
// point of this line is that a reader knows without asking whether the rule
// covers the request they have in mind.
func scopeOf(r schema.EgressRule) string {
	var methods string
	if len(r.Methods) > 0 {
		ms := append([]string(nil), r.Methods...)
		for i := range ms {
			ms[i] = strings.ToUpper(ms[i])
		}
		sort.Strings(ms)
		methods = strings.Join(ms, " and ") + " requests"
	}
	var pathPart string
	if len(r.Paths) > 0 {
		ps := append([]string(nil), r.Paths...)
		sort.Strings(ps)
		pathPart = "paths under " + strings.Join(ps, " and ")
	}
	switch {
	case methods != "" && pathPart != "":
		return methods + " to " + pathPart
	case methods != "":
		return methods + " only"
	case pathPart != "":
		return pathPart + " only"
	default:
		return ""
	}
}

// modeVerb reads as a sentence, which "block" does not.
func modeVerb(m schema.Mode) string {
	switch m {
	case schema.ModeBlock:
		return "blocked"
	case schema.ModeAllow:
		return "allowed through"
	case schema.ModeCapture:
		return "captured into the inbox"
	case schema.ModeMock:
		return "answered from a mock"
	case schema.ModeEmulate:
		return "answered by a local stand-in inside the app copy"
	case schema.ModeSandbox:
		return "sent to the provider's sandbox"
	case schema.ModeSynth:
		return "answered by a model"
	default:
		return string(m)
	}
}

func styleForMode(m schema.Mode) Style {
	switch m {
	case schema.ModeAllow, schema.ModeSandbox:
		return StyleWarn
	case schema.ModeBlock:
		return StyleGood
	case schema.ModeSynth:
		return StyleBad
	case schema.ModeCapture, schema.ModeMock, schema.ModeEmulate:
		// Answered inside the environment, so nothing left and nothing was
		// invented. Emulate is named here rather than left to fall through,
		// because it is the mode most easily mistaken for sandbox, which IS
		// warned about: both hand the request to a real service, and only one
		// of them is on a network with a route out.
		return StyleDim
	default:
		return StyleDim
	}
}

func newNetExplainCommand(env *Env) *cobra.Command {
	return &cobra.Command{
		Use:   "explain <method> <url>",
		Short: "Show what would happen to one request, and which rule decides",
		Long: strings.TrimSpace(`
Prints the result, the rule that decided it, and every other rule that matched.
It does not send the request.`),
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			req, err := parseRequest(args[0], args[1])
			if err != nil {
				return err
			}
			_, eng, err := loadPolicy(env)
			if err != nil {
				return err
			}
			d, chain := eng.Explain(req)
			caution := manifest.EgressCaution(d.RuleHost, d.Mode)

			if env.Out.Format == FormatJSON {
				doc := ExplainJSON{
					Request: req.String(), Mode: string(d.Mode), Allowed: d.Allowed(),
					Rule: d.RuleHost, Reason: d.Reason(), RateLimit: d.RateLimit,
					Credential: d.Credential, Fixtures: d.Fixtures, WebhookPath: d.WebhookPath,
					Emulator: d.Emulator, Record: d.Record, Caution: caution,
					Matched: make([]ExplainMatchJSON, 0, len(chain)),
				}
				for i, m := range chain {
					doc.Matched = append(doc.Matched, ExplainMatchJSON{
						Host: m.Rule.Host, Mode: string(m.Rule.Mode),
						Specificity: m.Specificity, Why: m.Why,
						// No rule won when a platform scope decided, and
						// marking the first as the winner would put an allow
						// beside a refusal.
						Winner: i == 0 && !d.ScopeDecided(),
					})
				}
				return env.Out.JSON(doc)
			}

			env.Out.Section(req.String())
			env.Out.Println("")
			env.Out.Printf("  %s\n\n", env.Out.S(styleForMode(d.Mode), strings.ToUpper(string(d.Mode))))
			env.Out.Printf("  %s\n\n", env.Out.Wrap(d.Reason(), 2))
			if caution != "" {
				// Its own paragraph, and in the warning style, so that it reads
				// as a caution with colour and without. The reason says which
				// rule decided; this says what that rule lets through.
				env.Out.Printf("  %s\n\n", env.Out.S(StyleWarn, env.Out.Wrap(caution, 2)))
			}

			var detail [][2]string
			if d.Credential != "" {
				detail = append(detail, [2]string{"Credential",
					d.Credential + " is swapped in before the request leaves the app copy."})
			}
			if d.RateLimit != "" {
				detail = append(detail, [2]string{"Rate limit", d.RateLimit})
			}
			if d.Fixtures != "" {
				detail = append(detail, [2]string{"Fixtures", d.Fixtures})
			}
			if d.Emulator != "" {
				detail = append(detail, [2]string{"Emulator",
					d.Emulator + " answers inside the app copy, at the provider's own hostname, " +
						"so your app reaches it without changing any address."})
			}
			if d.Record {
				detail = append(detail, [2]string{"Recording",
					"each real response is kept, sanitized, for af net record."})
			}
			if d.WebhookPath != "" {
				detail = append(detail, [2]string{"Webhooks", "delivered to " + d.WebhookPath})
			}
			for _, kv := range detail {
				env.Out.Printf("  %s%s\n", pad(kv[0], 13), env.Out.Wrap(kv[1], 15))
			}
			if len(detail) > 0 {
				env.Out.Println("")
			}

			switch {
			case d.ScopeDecided() && len(chain) > 0:
				// The rules that matched are still worth seeing, and none of
				// them decided, so none of them gets the arrow.
				env.Out.Printf("  %s\n\n", env.Out.Wrap(fmt.Sprintf(
					"%s matched this request and did not decide it, for the reason above.",
					plural(len(chain), "rule", "rules")), 2))
				for _, m := range chain {
					env.Out.Printf("     %s%s\n", pad(string(m.Rule.Mode), 9),
						env.Out.S(StyleBold, m.Rule.Host))
					env.Out.Printf("     %s%s\n", pad("", 9), env.Out.S(StyleDim, m.Why))
				}
			case len(chain) == 0:
				// The reason already says no rule matched. Repeating it here
				// would be the third sentence in a row saying one thing.
			case len(chain) == 1:
				env.Out.Println("  No other rule matches this request.")
			default:
				env.Out.Printf("  %s\n\n", env.Out.Wrap(fmt.Sprintf(
					"%d rules match this request. They are listed most specific first, and the "+
						"first one decides.", len(chain)), 2))
				for i, m := range chain {
					marker := "  "
					if i == 0 {
						marker = env.Out.S(StyleGood, "->")
					}
					env.Out.Printf("  %s %s%s\n", marker, pad(string(m.Rule.Mode), 9),
						env.Out.S(StyleBold, m.Rule.Host))
					env.Out.Printf("     %s%s\n", pad("", 9), env.Out.S(StyleDim, m.Why))
				}
			}
			return nil
		},
	}
}

// parseRequest turns a method and a URL from the command line into a request.
//
// It is strict about the URL because a typo that parses as a relative path
// would otherwise be explained against an empty host, and the answer would be
// confidently wrong rather than obviously wrong.
//
// The URL is redacted wherever a refusal quotes it. It is typed on a command
// line and read back in a terminal, a CI log and an agent's transcript, and a
// URL is where people put a token.
func parseRequest(method, raw string) (policy.Request, error) {
	var req policy.Request
	method, err := policy.ParseMethod(method, raw)
	if err != nil {
		// Only the address is quoted. What was in the method's place is most
		// often the address itself, given first, and it was quoted whole.
		return req, aferrors.Coded(aferrors.AFNET002,
			"request", secret.RedactURL(raw), "detail", err.Error())
	}

	if !strings.Contains(raw, "://") {
		// A bare host is what people type, so accept it rather than refusing
		// on a technicality, and assume the scheme the environment mostly
		// speaks.
		raw = "https://" + raw
	}
	u, err := secret.ParseURL(raw)
	if err != nil {
		return req, aferrors.Wrap(err, aferrors.AFNET002,
			"request", method+" "+secret.RedactURL(raw), "detail", err.Error())
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return req, aferrors.Coded(aferrors.AFNET002,
			"request", method+" "+secret.RedactURL(raw), "detail", fmt.Sprintf("the scheme %q is not http or https", u.Scheme))
	}
	if u.Hostname() == "" {
		return req, aferrors.Coded(aferrors.AFNET002,
			"request", method+" "+secret.RedactURL(raw), "detail", fmt.Sprintf("%q names no host", secret.RedactURL(raw)))
	}
	// A pattern is not a destination. Asked about https://*.zapier.com/, the
	// policy matched the star as a literal label and answered ALLOW for a host
	// no request can ever carry, which is confidently wrong in exactly the way
	// the strictness above exists to prevent.
	if strings.Contains(u.Hostname(), "*") {
		return req, aferrors.Coded(aferrors.AFNET002,
			"request", method+" "+secret.RedactURL(raw), "detail",
			fmt.Sprintf("%q is a pattern, and a request goes to one host. Ask about a host the pattern matches", u.Hostname()))
	}

	req.Host = u.Hostname()
	req.Method = method
	req.TLS = u.Scheme == "https"
	req.Path = u.EscapedPath()
	if req.Path == "" {
		req.Path = "/"
	}
	if p := u.Port(); p != "" {
		n, convErr := strconv.Atoi(p)
		if convErr != nil || n <= 0 || n > 65535 {
			return req, aferrors.Coded(aferrors.AFNET002,
				"request", method+" "+secret.RedactURL(raw), "detail", fmt.Sprintf("the port %q is not valid", p))
		}
		req.Port = n
	}
	return req, nil
}

// DecisionJSON is one line of af net log.
//
// Every fact the sidecar records about a request appears here, and
// TestEveryFactTheSidecarRecordsReachesASurface holds it to that. The keys
// below the first block were recorded on every request and published on none
// of them, which meant the one question the sandbox exists to answer, "did the
// credential actually get swapped", had no answer a script could read. A field
// the proxy spends a line writing and no surface can show is a field that does
// not exist as far as anybody outside the container is concerned.
type DecisionJSON struct {
	At      string `json:"at"`
	Request string `json:"request"`
	Mode    string `json:"mode"`
	Rule    string `json:"rule,omitempty"`
	Allowed bool   `json:"allowed"`
	Status  int    `json:"status,omitempty"`
	Bytes   int64  `json:"bytes,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Error   string `json:"error,omitempty"`

	// Substituted and Synthesized are never omitted, because false is the
	// answer somebody is checking for. A key that disappears when it is false
	// makes "the credential was not swapped" and "this build does not report
	// swaps" the same document.
	Substituted bool `json:"substituted"`
	Synthesized bool `json:"synthesized"`
	// Pack and Fixture name what answered a mocked request.
	Pack    string `json:"pack,omitempty"`
	Fixture string `json:"fixture,omitempty"`
	// RequestBytes and RequestType describe an upload a mock route discarded:
	// how many bytes arrived and their media type. Omitted when nothing was
	// discarded, because zero bytes is the answer for every other request.
	RequestBytes int64  `json:"request_bytes,omitempty"`
	RequestType  string `json:"request_type,omitempty"`
	// Emulator names which emulator answered, and KeyID is the access key
	// identifier the request was signed with, never the secret.
	//
	// The pair is what makes an emulated call auditable. An emulator verifies
	// no signature, so a script asking "did anything reach the events store
	// carrying a key nobody meant to use" has nothing else to read.
	Emulator string `json:"emulator,omitempty"`
	KeyID    string `json:"key_id,omitempty"`
	// Peer is the address inside the app copy that a refused call came from.
	Peer string `json:"peer,omitempty"`
	// Duration is how long the request took, WaitedMs how much of that the
	// policy itself held it for, and Limit that rate in words. Without the
	// last two, a request the policy deliberately slowed reads as an
	// application that is simply slow.
	Duration string `json:"duration,omitempty"`
	WaitedMs int64  `json:"waited_ms,omitempty"`
	Limit    string `json:"limit,omitempty"`
	// Via says how the request arrived: as a proxy request from a client that
	// read its proxy variables, or transparently from one that did not.
	Via string `json:"via,omitempty"`
	// HostOnly marks a decision made without seeing the path or the method,
	// which is every HTTPS request until the environment certificate lands. A
	// reader comparing a rule to a decision needs to know the rule could only
	// half apply.
	HostOnly bool `json:"host_only,omitempty"`
	// Browser says the test browser asked, and not a service.
	Browser bool `json:"browser,omitempty"`
	// Credential says whether a page carried a credential of its own under a sandbox
	// rule: yes, no or unknown.
	Credential string `json:"credential,omitempty"`
	// Stream marks a connection that was not HTTP, decided on the name in its
	// handshake with nothing inside it read.
	Stream bool `json:"stream,omitempty"`
	// Seq is the sidecar's own ordering, which survives lines sharing a
	// timestamp.
	Seq uint64 `json:"seq,omitempty"`
}

func newNetLogCommand(env *Env) *cobra.Command {
	var limit int
	var blockedOnly bool
	var branch string
	cmd := &cobra.Command{
		Use:   "log",
		Short: "Show every outside call the app copy tried to make",
		Long: strings.TrimSpace(`
Lists each outgoing request, allowed or blocked, with the rule that decided it.
Use it to check whether anything reached a service such as Stripe.`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			o, err := orchestrator(env, branch, false)
			if err != nil {
				return err
			}
			decisions, err := o.Decisions(cmd.Context(), limit)
			if err != nil {
				return err
			}
			if blockedOnly {
				kept := decisions[:0]
				for _, d := range decisions {
					if !d.Allowed {
						kept = append(kept, d)
					}
				}
				decisions = kept
			}

			if env.Out.Format == FormatJSON {
				docs := make([]DecisionJSON, 0, len(decisions))
				for _, d := range decisions {
					docs = append(docs, decisionDoc(d))
				}
				return env.Out.JSON(docs)
			}

			if len(decisions) == 0 {
				env.Out.Empty("Nothing has been decided yet. The log records every request the "+
					"app copy tried to make and what happened to it.",
					"Start the app copy with", "af up")
				return nil
			}
			rows := make([][]string, 0, len(decisions))
			for _, d := range decisions {
				mark := env.Out.S(StyleGood, "block")
				if d.Allowed {
					mark = env.Out.S(StyleWarn, d.Mode)
				} else if d.Mode != "block" {
					mark = env.Out.S(StyleAccent, d.Mode)
				}
				rule := d.Rule
				if rule == "" {
					rule = env.Out.S(StyleDim, "(default)")
				}
				rows = append(rows, []string{
					shortTime(d.AtRaw), mark, decisionRequest(d), rule, outcomeOf(d),
				})
			}
			env.Out.Table([]Column{
				Col("TIME"), Col("MODE"), Flex("REQUEST"), Col("RULE"), Col("OUTCOME"),
			}, rows)
			return nil
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 200, "How many requests to show, most recent last")
	cmd.Flags().BoolVar(&blockedOnly, "blocked", false, "Show only blocked requests")
	cmd.Flags().StringVar(&branch, "branch", "", "Git branch whose app copy to read (default: the current branch)")
	return cmd
}

// decisionDoc is the whole translation from what the sidecar decided to what a
// script reads.
//
// A function rather than a literal inside the command, so that a test can
// check every key is filled. Declaring a key and never assigning it produces
// JSON that is valid, parses, and lies by omission, and the struct tag alone
// cannot tell the difference.
func decisionDoc(d local.Decision) DecisionJSON {
	return DecisionJSON{
		At: d.AtRaw, Request: decisionRequest(d), Mode: d.Mode,
		Rule: d.Rule, Allowed: d.Allowed, Status: d.Status,
		Bytes: d.Bytes, Reason: d.Reason, Error: d.Error,
		Substituted: d.Substituted, Synthesized: d.Synthesized,
		Pack: d.Pack, Fixture: d.Fixture,
		RequestBytes: d.RequestBytes, RequestType: d.RequestType,
		Emulator: d.Emulator, KeyID: d.KeyID, Peer: d.Peer,
		Duration: d.Duration, WaitedMs: d.WaitedMs, Limit: d.Limit,
		Via: d.Via, HostOnly: d.HostOnly, Stream: d.Stream, Seq: d.Seq,
		Browser: d.Browser, Credential: d.Credential,
	}
}

func decisionRequest(d local.Decision) string {
	scheme := "http"
	if d.TLS {
		scheme = "https"
	}
	host := d.Host
	// The port is shown unless it is the default one for the scheme, which
	// everybody already knows and which would only make the line longer.
	if d.Port != 0 && (!d.TLS || d.Port != 443) && (d.TLS || d.Port != 80) {
		host = net.JoinHostPort(host, strconv.Itoa(d.Port))
	}
	return fmt.Sprintf("%s %s://%s%s", d.Method, scheme, host, d.Path)
}

func outcomeOf(d local.Decision) string {
	out := ""
	switch {
	case d.Error != "":
		out = d.Error
	case d.Status == 0:
		out = ""
	case d.Bytes > 0:
		out = fmt.Sprintf("%d, %s", d.Status, humanBytes(uint64(d.Bytes)))
	default:
		out = strconv.Itoa(d.Status)
	}
	// A shaped request says so, here rather than nowhere.
	//
	// The sidecar has always recorded the wait and nothing showed it, so a
	// request the policy deliberately slowed by half a second was
	// indistinguishable in this table from an application that is simply
	// slow. That is the wrong answer to give somebody debugging latency,
	// because it sends them to profile their own code.
	// An invented response says so, here rather than nowhere. Before this the
	// only difference between a charge Stripe made and one a model wrote was
	// the word in the MODE column, and a reader auditing an incident is
	// entitled to something less subtle than that.
	if d.Synthesized {
		if out == "" {
			out = "invented by a model"
		} else {
			out += ", invented by a model"
		}
	}
	// And a mocked one says which fixture answered it. The sidecar has
	// recorded both halves from the beginning, against its own comment that a
	// mock which cannot name its fixture is a mock nobody can debug.
	if d.Fixture != "" {
		from := "from " + d.Fixture
		if d.Pack != "" {
			from = "from " + d.Pack + "/" + d.Fixture
		}
		if out == "" {
			out = from
		} else {
			out += ", " + from
		}
	}
	// An upload that was discarded says so, with its size and type, because
	// that is the whole record of it: the bytes were never kept, so this line
	// is what an auditor can read about what was sent.
	if d.RequestBytes > 0 {
		received := "received " + humanBytes(uint64(d.RequestBytes))
		if d.RequestType != "" {
			received += " " + d.RequestType
		}
		out = join(out, received+", discarded")
	}
	if d.Browser {
		out = join(out, "asked by the test browser")
		switch d.Credential {
		case "yes":
			out += " with a credential of the page's own"
		case "unknown":
			out += ", and whether it carried a credential could not be seen"
		}
	}
	if d.WaitedMs > 0 {
		held := fmt.Sprintf("held %dms", d.WaitedMs)
		if d.Limit != "" {
			held += " by " + d.Limit
		}
		out = join(out, held)
	}
	// Whether the credential was swapped is the question the sandbox exists to
	// answer, and until now the answer was in the sidecar's log and nowhere a
	// person or a script could reach. A row that reached a real service and a
	// row that reached a sandbox looked identical.
	if d.Substituted {
		out = join(out, "sandbox credential")
	}
	return out
}

// join puts the next clause after the outcome, or makes it the outcome when
// there is nothing yet to put it after.
func join(out, next string) string {
	if out == "" {
		return next
	}
	return out + ", " + next
}

// shortTime keeps the clock time and drops the date, because every line in one
// run shares the date and repeating it in every row buries the part that
// differs.
func shortTime(raw string) string {
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return raw
	}
	return t.Local().Format("15:04:05")
}
