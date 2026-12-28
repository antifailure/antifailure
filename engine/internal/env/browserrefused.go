package env

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/antifailure/antifailure/engine/internal/egress"
	"github.com/antifailure/antifailure/engine/internal/explore"
	"github.com/antifailure/antifailure/engine/internal/policy"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// What it means that the rules kept a page from a host.
//
// A page that loads its sign in, its payment form or its own scripts from a host no
// rule mentions does not work, and a workflow on it does not pass. That is a gap in
// the setup. Reading it as a bug would blame the change, and reading every failure
// beside it as a gap would let one refused tracker hide a bug. So the runner says what
// the page asked for and whether the page shows that it needed it, the sidecar's log
// says what was refused and by which rule, and only the two together move a result.

// RefusedRequest is one host a page asked for and did not get, as the runner saw it.
type RefusedRequest struct {
	Host string `json:"host"`
	Port int    `json:"port"`
	// Kind is what was asked for: document, script, stylesheet, fetch and so on.
	Kind string `json:"kind"`
	// Needed is yes when the page shows it could not do without it, and unknown.
	Needed string `json:"needed"`
}

var (
	refusedHost = regexp.MustCompile(`^[A-Za-z0-9._:\[\]-]{1,253}$`)
	refusedKind = regexp.MustCompile(`^[a-z]{1,24}$`)
)

// readRefused keeps what has the shape of a host and a kind. A page chooses the host,
// and it is written into a report and into a rule somebody pastes.
func readRefused(in []RefusedRequest) []RefusedRequest {
	return slices.DeleteFunc(in, func(r RefusedRequest) bool {
		return !refusedHost.MatchString(r.Host) || !refusedKind.MatchString(r.Kind) || (r.Needed != "yes" && r.Needed != "unknown")
	})
}

// browserWatch is what this run knows about its browsers that no result carries.
type browserWatch struct {
	mu sync.Mutex
	// broken is why nothing could carry a connection to the sidecar.
	broken string
	// notes are what the report has to say about the browser, once each.
	notes []string
	// unwatched is why the report cannot say what a browser or a device reached.
	unwatched []string
	refused   map[string][]RefusedRequest
}

func (w *browserWatch) cannotCarry(why string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.broken = why
	w.say(&w.notes, "the test browser reached nothing outside the application, whatever the rules say: "+why)
}

// say adds a line that is not there yet. The caller holds mu.
func (w *browserWatch) say(to *[]string, line string) {
	if !slices.Contains(*to, line) {
		*to = append(*to, line)
	}
}

// adopt takes over what another environment of the same run has to say.
func (w *browserWatch) adopt(other *browserWatch) {
	other.mu.Lock()
	notes, unwatched := slices.Clone(other.notes), slices.Clone(other.unwatched)
	other.mu.Unlock()
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, n := range notes {
		w.say(&w.notes, n)
	}
	for _, u := range unwatched {
		w.say(&w.unwatched, u)
	}
}

// answered reads whether the runner used the gate it was given.
func (w *browserWatch) answered(surface string, gated bool, stdout []byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	switch surface {
	case "ios", "android":
		w.say(&w.unwatched, "What the app on the phone reached is not known: a phone does not follow the rules for outside calls.")
		return
	case "desktop":
		w.say(&w.unwatched, "What the desktop application reached is not known: it does not follow the rules for outside calls.")
		return
	}
	if !gated {
		return
	}
	var doc struct {
		Gate *struct {
			Used    bool                        `json:"used"`
			Refused map[string][]RefusedRequest `json:"refused"`
		} `json:"gate"`
	}
	if err := json.Unmarshal(stdout, &doc); err != nil {
		// Whoever reads the result says that it cannot be read.
		return
	}
	if doc.Gate == nil || !doc.Gate.Used {
		w.say(&w.unwatched, "What the test browser reached is not known: the runner is older than this version and does not "+
			"follow the rules for outside calls. Run af runner install.")
		return
	}
	w.refused = map[string][]RefusedRequest{}
	for session, asked := range doc.Gate.Refused {
		w.refused[session] = readRefused(asked)
	}
}

// BrowserNotes are lines for a run's notes, and BrowserUnwatched are the reasons a
// report cannot say what a browser or a device reached.
func (o *Orchestrator) BrowserNotes() []string {
	o.browser.mu.Lock()
	defer o.browser.mu.Unlock()
	return slices.Clone(o.browser.notes)
}

// BrowserUnwatched is why the outbound counts do not cover everything that was driven.
func (o *Orchestrator) BrowserUnwatched() []string {
	o.browser.mu.Lock()
	defer o.browser.mu.Unlock()
	return slices.Clone(o.browser.unwatched)
}

// refusalAccount is what the refusals of one result come to.
type refusalAccount struct {
	// needed are hosts no rule mentions that the page could not do without, and
	// perhaps are the ones nothing on the page decides.
	needed, perhaps []string
	// local are other places on this machine, and inside are names only services know.
	local, inside []string
	// private are hosts a rule lets through whose name leads to an address on a private
	// network, each with that address. The sidecar goes there only when a rule names it.
	private [][2]string
	// page is whether what the browser stood on in the end was a refusal, and not a page
	// of the application's.
	page bool
	// broken is why nothing was carried, when nothing was.
	broken string
}

// privateAddress finds the address in what the sidecar says about one.
var privateAddress = regexp.MustCompile(`(\d+\.\d+\.\d+\.\d+|[0-9a-f:]+:[0-9a-f:]+) is a private address`)

// account puts what the runner saw beside the sidecar's own log. A host the log does
// not have as refused is left out: a page can make an answer look like the gate's. A
// host that a rule blocks by name is left out as well, because the page is meant to
// work without it.
func account(refused []RefusedRequest, log refusalLog) refusalAccount {
	var a refusalAccount
	if len(refused) == 0 {
		return a
	}
	if log.broken != "" {
		a.broken = log.broken
		return a
	}
	add := func(to *[]string, host string) {
		if !slices.Contains(*to, host) {
			*to = append(*to, host)
		}
	}
	for _, r := range refused {
		decisions := log.decisions
		if !log.readable {
			decisions = log.wouldRefuse(r)
		}
		for _, d := range decisions {
			if d.Browser && d.Allowed && d.Status == http.StatusBadGateway && d.Host == strings.ToLower(r.Host) {
				if m := privateAddress.FindStringSubmatch(d.Error); m != nil && !slices.Contains(a.private, [2]string{r.Host, m[1]}) {
					a.private = append(a.private, [2]string{r.Host, m[1]})
					a.page = a.page || r.Kind == "document"
				}
			}
			if !d.Browser || d.Allowed || d.Mode != "block" || d.Rule != "" {
				continue
			}
			switch host := strings.ToLower(r.Host); {
			case d.Via == "internal" && d.Host == host:
				add(&a.inside, r.Host)
			case egress.OnThisMachine(d.Host) && d.Host == net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(r.Port)):
				add(&a.local, d.Host)
			case strings.TrimSuffix(d.Host, ".") != strings.TrimSuffix(host, "."):
			case r.Needed == "yes":
				add(&a.needed, r.Host)
				a.page = a.page || r.Kind == "document"
			default:
				add(&a.perhaps, r.Host)
			}
		}
	}
	return a
}

// atMost names a few hosts and counts the rest.
func atMost(hosts []string) string {
	const most = 5
	if len(hosts) <= most {
		return strings.Join(hosts, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(hosts[:most], ", "), len(hosts)-most)
}

// rulesFor are the lines to paste for a few hosts.
func rulesFor(hosts []string) string {
	var rules []string
	for _, h := range hosts[:min(len(hosts), 5)] {
		rules = append(rules, "- { host: "+h+", mode: allow }")
	}
	return strings.Join(rules, " and ")
}

// gapSentence names the hosts and the lines to paste.
func gapSentence(hosts []string) string {
	it := "it"
	if len(hosts) > 1 {
		it = "them"
	}
	return fmt.Sprintf("The setup has a gap: no egress rule mentions %s, so the test browser was kept from %s, and this page asked for %s. "+
		"Add %s under egress.rules in antifailure.yaml. The rule opens the host for your services too, so look twice at one this change added.",
		atMost(hosts), it, it, rulesFor(hosts))
}

// verdictOf is a result as it can be moved. signIn is whether it ended at a sign in.
type verdictOf struct {
	Verdict, Cause, Detail *string
	Steps                  *[]string
	signIn                 bool
}

// judge moves one result, and reports whether its verdict changed.
//
// Only a result that is not a pass is touched. A page that answered with an error of
// its own stays a failure, and so does one where nothing shows that the refused host
// mattered: the refusal is listed beside it.
func (a refusalAccount) judge(v verdictOf) bool {
	if *v.Verdict == "pass" || *v.Verdict == "flaky" {
		return false
	}
	// An error is the application's own unless it is the refusal the browser stood on,
	// or a sign in whose form somebody else draws.
	own := *v.Cause == "application-error" && !a.page && !v.signIn
	var first, beside []string
	gap := a.needed
	if *v.Verdict != "fail" {
		// Nothing was held against the application, so there is no bug to hide.
		gap = append(slices.Clone(a.needed), a.perhaps...)
	} else if len(a.perhaps) > 0 {
		beside = append(beside, fmt.Sprintf("The egress rules also refused %s, which no rule mentions. Nothing on the page shows whether that mattered, so this is still a failure.", atMost(a.perhaps)))
	}
	switch {
	case a.broken != "":
		first = append(first, "The test browser could not reach anything outside the application: "+strings.TrimSuffix(a.broken, ".")+". This page asked for something there.")
	case len(gap) > 0 && own:
		beside = append(beside, fmt.Sprintf("The egress rules also kept the page from %s, which no rule mentions. The error is the application's own.", atMost(gap)))
	case len(gap) > 0:
		first = append(first, gapSentence(gap))
	}
	if len(a.private) > 0 && a.page {
		p := a.private[0]
		first = append(first, fmt.Sprintf("The setup has a gap: a rule lets the test browser go to %s, but the name leads to %s, an address on a private network, and the sidecar goes to one only when a rule names it. "+
			"If that is meant, add %s under egress.rules in antifailure.yaml. The rule opens the address for your services too.", p[0], p[1], rulesFor([]string{p[1]})))
	}
	if len(a.inside) > 0 {
		beside = append(beside, fmt.Sprintf("The page asked for %s, a name only the services know. A visitor's browser cannot open it either. Use the application's public address.", atMost(a.inside)))
	}
	if len(a.local) > 0 {
		beside = append(beside, fmt.Sprintf("The page asked for %s on the machine the test runs on, which is not the application. No rule opens it.", atMost(a.local)))
	}
	said := []string{*v.Detail}
	if a.page && len(first) > 0 && *v.Cause == "application-error" {
		// The runner read the refusal as an answer of the application's.
		said = nil
		if v.Steps != nil {
			*v.Steps = slices.DeleteFunc(*v.Steps, func(s string) bool { return strings.HasPrefix(s, "Got: ") })
		}
	}
	*v.Detail = strings.Join(slices.Concat(first, said, beside), " ")
	if len(first) == 0 || own || *v.Verdict == "blocked" {
		return false
	}
	*v.Verdict, *v.Cause = "blocked", "environment-incomplete"
	return true
}

// endedAtSignIn is whether the last thing a workflow did was sign in. The page it was
// for is the next step, and there is none when the sign in failed.
func endedAtSignIn(steps []string) bool {
	return len(steps) > 0 && strings.HasPrefix(steps[len(steps)-1], "Sign in as ")
}

// explainRefusals moves the results of a run that the rules, and not the change, kept
// from passing.
func (o *Orchestrator) explainRefusals(ctx context.Context, envID string, report *TestReport) {
	asked := slices.ContainsFunc(report.Results, func(r WorkflowResult) bool { return len(r.Refused) > 0 })
	if !asked {
		return
	}
	log := o.refusalLog(ctx, envID)
	for i := range report.Results {
		r := &report.Results[i]
		was := r.Outcome.Verdict
		if account(r.Refused, log).judge(verdictOf{&r.Outcome.Verdict, &r.Outcome.Cause, &r.Outcome.Detail, &r.Outcome.Reproduction, endedAtSignIn(r.Steps)}) {
			switch was {
			case "fail":
				report.Failed--
			case "unverified":
				report.Unverified--
			}
			report.Blocked++
		}
	}
}

// explainExplored does the same for explorations and for the access probe, whose
// sessions the runner names after what they did.
func (o *Orchestrator) explainExplored(ctx context.Context, report *explore.Report) {
	o.browser.mu.Lock()
	refused := o.browser.refused
	o.browser.mu.Unlock()
	if len(refused) == 0 {
		return
	}
	log := o.refusalLog(ctx, "")
	for i := range report.Explorations {
		x := &report.Explorations[i]
		mine := refused["explore-"+x.Name]
		if x.Name == "access-probe" {
			for name, asked := range refused {
				if strings.HasPrefix(name, "access-") {
					mine = append(mine, asked...)
				}
			}
		}
		a := account(mine, log)
		a.judge(verdictOf{&x.Outcome.Verdict, &x.Outcome.Cause, &x.Outcome.Detail, nil, false})
		// An exploration passes whatever it found, so one that never got to its goal
		// has to say what was in the way.
		if x.Outcome.Verdict == "pass" && !x.Reached && len(a.needed) > 0 {
			x.Outcome.Detail = gapSentence(a.needed) + " " + x.Outcome.Detail
		}
	}
}

// refusalLog is what the sidecar wrote down, whether it could be read, and why nothing
// was carried when nothing was.
type refusalLog struct {
	decisions []local.Decision
	readable  bool
	broken    string
	manifest  *schema.Manifest
}

// refusalLog reads the log of one environment, which is this run's own when it is not
// named.
func (o *Orchestrator) refusalLog(ctx context.Context, envID string) refusalLog {
	read := o.readDecisions
	if read == nil {
		read = func(ctx context.Context, limit int) ([]local.Decision, error) {
			rt, err := o.sidecarRuntime(ctx)
			if err != nil {
				return nil, err
			}
			defer rt.close()
			return rt.Decisions(ctx, cmp.Or(envID, o.envID), limit)
		}
	}
	decisions, err := read(ctx, -1)
	o.browser.mu.Lock()
	defer o.browser.mu.Unlock()
	return refusalLog{decisions, err == nil && decisions != nil, o.browser.broken, o.opts.Manifest}
}

// wouldRefuse asks the rules themselves about one request, for a cluster, where the
// sidecar's log cannot be read. The rules are the ones the sidecar has, and so is the
// code that reads them.
func (l refusalLog) wouldRefuse(r RefusedRequest) []local.Decision {
	d := local.Decision{Host: strings.ToLower(r.Host), Mode: string(schema.ModeBlock), Browser: true}
	if at := net.JoinHostPort(strings.Trim(d.Host, "[]"), strconv.Itoa(r.Port)); egress.OnThisMachine(at) {
		d.Host = at
		return []local.Decision{d}
	}
	if l.manifest == nil {
		return []local.Decision{d}
	}
	if slices.ContainsFunc(l.manifest.Services, func(s schema.Service) bool { return s.Name == d.Host }) {
		d.Via = "internal"
		return []local.Decision{d}
	}
	rules, err := policy.NewForManifest(l.manifest)
	if err != nil {
		return nil
	}
	said := rules.Evaluate(policy.Request{Method: http.MethodGet, Host: d.Host, Port: r.Port, Path: "/", TLS: r.Port == 443})
	if said.Allowed() {
		return nil
	}
	d.Rule = said.RuleHost
	return []local.Decision{d}
}

// namePreviousRelease says what the pages of the previous release asked for, because
// its environment is gone when the report counts what left.
func (o *Orchestrator) namePreviousRelease(decisions []local.Decision) {
	e := egress.Summarise(slices.DeleteFunc(slices.Clone(decisions), func(d local.Decision) bool { return !d.Browser }))
	if e.Allowed+e.Refused+e.Mocked+e.Captured == 0 {
		return
	}
	line := fmt.Sprintf("the pages of the previous release, which the rolling deploy check ran, made %d requests to other hosts that were allowed, "+
		"%d that were refused and %d that were mocked. The outbound counts leave them out", e.Allowed, e.Refused, e.Mocked)
	if len(e.BrowserSurprises) > 0 {
		line += ". No rule mentions " + atMost(e.BrowserSurprises)
	}
	if len(e.MadeUp) > 0 {
		line += ". Made-up names that are reserved for tests: " + atMost(e.MadeUp)
	}
	o.browser.mu.Lock()
	defer o.browser.mu.Unlock()
	o.browser.say(&o.browser.notes, line)
}
