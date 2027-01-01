package detect

// Drafting the env block of the first web service.
//
// Detection already finds every variable the code reads. This file turns each
// one into a manifest entry or a stated reason for leaving it out, so that a
// first run does not need a hand written list. The rule that governs all of it:
// a value the draft writes is a literal only where the draft has a reason no
// outside party issued it (the admin address). Everything else is either a
// name the engine makes, a sandbox key the proxy swaps, or left unset with the
// reason written down.

import (
	"fmt"
	"sort"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/internal/supabasenames"
	"github.com/antifailure/antifailure/engine/internal/webhook"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Classes say what the draft did with a variable. They are the words the init
// summary and the JSON report use, so they are a fixed set.
const (
	EnvClassProvided  = "provided"  // the engine or the database block supplies it
	EnvClassGenerated = "generated" // a random secret setup makes
	EnvClassDerived   = "derived"   // the engine derives it from the environment
	EnvClassSandbox   = "sandbox"   // a test mode key the proxy substitutes
	EnvClassValue     = "value"     // a literal the draft sets
	EnvClassUnset     = "unset"     // left unset, with a known reason (third party, public, removed)
	EnvClassUnknown   = "unknown"   // left unset because nothing says what the variable is for
)

// EnvDecision is one variable the env draft decided about, and why.
type EnvDecision struct {
	Name     string `json:"name"`
	Class    string `json:"class"`
	Why      string `json:"why"`
	Evidence string `json:"evidence,omitempty"`
}

// adminEmailNames are the variables that name the one address an application
// lets into its admin pages. The draft sets them to the admin persona's address,
// so that /admin works in the environment without a hand typed value.
var adminEmailNames = map[string]bool{
	"ADMIN_EMAIL": true, "ADMIN_EMAILS": true, "ADMIN_USER_EMAIL": true,
	"SUPERUSER_EMAIL": true, "OWNER_EMAIL": true,
}

// draftEnv decides every variable detection found. It returns the entries for
// the first web service and the decisions, sorted by name. A manifest with no
// web service has nowhere to put an env block, so the caller does not call it.
func draftEnv(findings []Finding, m *schema.Manifest) ([]schema.EnvVar, []EnvDecision) {
	if m == nil {
		return nil, nil
	}
	names := envNamesWithEvidence(findings)
	d := newEnvDraft(m)
	var entries []schema.EnvVar
	var decisions []EnvDecision
	for _, name := range sortedEnvNames(names) {
		entry, decision := d.classify(name, names[name])
		if decision != nil && decision.Class == EnvClassUnknown && localLogin(m.Name, name, names) {
			entry = &schema.EnvVar{Name: name}
			decision = newDecision(name, EnvClassGenerated, "generated for the application's local login", names[name])
		}
		if entry != nil {
			entries = append(entries, *entry)
		}
		if decision != nil {
			decisions = append(decisions, *decision)
		}
	}
	return entries, decisions
}

// envNamesWithEvidence maps every variable detection found to the file that
// showed it, keeping the first file seen so the result does not depend on map
// order.
func envNamesWithEvidence(findings []Finding) map[string]string {
	out := map[string]string{}
	for _, f := range OfKind(findings, KindEnvVar) {
		if _, seen := out[f.Subject]; !seen {
			out[f.Subject] = f.Evidence
		}
	}
	return out
}

func sortedEnvNames(names map[string]string) []string {
	out := make([]string, 0, len(names))
	for name := range names {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// envDraft holds what the classification needs from the rest of the draft.
type envDraft struct {
	m         *schema.Manifest
	supabase  bool
	urlEnv    string
	sourceEnv string
	provided  map[string]bool
	removed   map[string]bool
	// derived maps a name the engine derives to the provider it belongs to.
	derived map[string]string
	// sandbox maps the credential of each sandbox rule to its host.
	sandbox map[string]string
	// catalog maps each name a catalog entry claims to that entry.
	catalog map[string]*ThirdParty
	// admin is the address of the first admin persona, or empty.
	admin   string
	hasCron bool
}

func newEnvDraft(m *schema.Manifest) *envDraft {
	d := &envDraft{
		m:        m,
		provided: setOf(supabasenames.ProvidedEnvNames()),
		removed:  setOf(supabasenames.RemovedEnvNames()),
		derived:  map[string]string{},
		sandbox:  map[string]string{},
		catalog:  map[string]*ThirdParty{},
	}
	if m.Database != nil {
		d.supabase = m.Database.Provider == schema.DBSupabase
		d.urlEnv = m.Database.URLEnv
		d.sourceEnv = m.Database.SourceURLEnv
	}
	if m.HasPostgres() && d.urlEnv == "" {
		d.urlEnv = "DATABASE_URL"
	}
	if m.Egress != nil {
		d.readRules(m.Egress.Rules)
	}
	for _, s := range m.Services {
		if s.IsHTTPCron() {
			d.hasCron = true
		}
	}
	for _, p := range m.Personas {
		if p.Role == "admin" && p.Email != "" {
			d.admin = p.Email
			break
		}
	}
	for i := range thirdParties {
		tp := &thirdParties[i]
		for _, name := range append(append([]string(nil), tp.EnvHints...), tp.Credential) {
			if name == "" {
				continue
			}
			if _, claimed := d.catalog[name]; !claimed {
				d.catalog[name] = tp
			}
		}
	}
	return d
}

// readRules takes from the draft's egress rules the two things the classification
// needs: which credentials are sandbox keys, and which webhook secrets the
// engine derives. The derived name is computed the way the engine computes it,
// from the provider the rule's host belongs to.
func (d *envDraft) readRules(rules []schema.EgressRule) {
	for _, r := range rules {
		if r.Mode == schema.ModeSandbox && r.Credential != "" {
			d.sandbox[r.Credential] = r.Host
		}
		if r.WebhookPath == "" {
			continue
		}
		if provider := webhook.ForHost(r.Host); provider != "" {
			if name := webhook.SecretEnvFor(provider); name != "" {
				d.derived[name] = provider
			}
		}
	}
}

// classify applies the rules in order and returns the entry, the decision, or
// both. A nil entry means the draft sets nothing; a nil decision means the
// variable is not worth a line (platform noise, or the database source).
func (d *envDraft) classify(name, evidence string) (*schema.EnvVar, *EnvDecision) {
	switch {
	case isPlatformEnvName(name), name == d.sourceEnv:
		return nil, nil
	case name == d.urlEnv:
		return nil, newDecision(name, EnvClassProvided, "the database block supplies it", evidence)
	}
	if entry, decision, ok := d.supabaseName(name, evidence); ok {
		return entry, decision
	}
	if entry, decision, ok := d.derivedName(name, evidence); ok {
		return entry, decision
	}
	if entry, decision, ok := d.sandboxOrThirdParty(name, evidence); ok {
		return entry, decision
	}
	if entry, decision, ok := d.adminOrGenerated(name, evidence); ok {
		return entry, decision
	}
	if isBrowserPublicName(name) {
		return nil, newDecision(name, EnvClassUnset,
			"a public setting the application reads; set it in antifailure.yaml if the app copy needs one", evidence)
	}
	return nil, newDecision(name, EnvClassUnknown,
		fmt.Sprintf("read by %s; its purpose is unknown, so nothing was set", evidence), evidence)
}

// supabaseName handles the names the engine supplies from a Supabase branch. The
// declaration is not required, so no value is ever demanded for it and
// production's value can never be the fallback. The names the provider removes
// are left unset, because the branch has nothing to give them.
func (d *envDraft) supabaseName(name, evidence string) (*schema.EnvVar, *EnvDecision, bool) {
	if !d.supabase {
		return nil, nil, false
	}
	if d.provided[name] {
		optional := false
		return &schema.EnvVar{Name: name, Required: &optional},
			newDecision(name, EnvClassProvided, "supplied by the app copy's own Supabase branch", evidence), true
	}
	if d.removed[name] {
		return nil, newDecision(name, EnvClassUnset,
			"the provider removes it because an app copy has no value to give it", evidence), true
	}
	return nil, nil, false
}

// derivedName handles the two secrets the engine makes for the environment
// itself: the platform cron secret, and the signing secret of a webhook the
// draft receives. Both are declared required, so the secret chain supplies them.
func (d *envDraft) derivedName(name, evidence string) (*schema.EnvVar, *EnvDecision, bool) {
	if name == "CRON_SECRET" && d.hasCron {
		return &schema.EnvVar{Name: name},
			newDecision(name, EnvClassDerived, "made by the app copy for the platform's cron calls", evidence), true
	}
	if provider, ok := d.derived[name]; ok {
		return &schema.EnvVar{Name: name},
			newDecision(name, EnvClassDerived,
				fmt.Sprintf("made by the app copy, which signs the %s webhook with it", provider), evidence), true
	}
	return nil, nil, false
}

// sandboxOrThirdParty leaves every third party credential unset, except the
// one the draft runs in sandbox mode, which the proxy replaces with a test key.
//
// A name is third party when a catalog entry names it exactly, or when its first
// word is a vendor and the name holds a credential word (KEY, SECRET, ENDPOINT and
// so on). A vendor word alone is not enough: API_VERSION is not a credential, and
// the generic words in genericVendorWords are shared by too many applications to
// say whose a name is. Anything that falls out of this is not refused here; the
// generated check below still refuses the names a vendor issued, on every word.
func (d *envDraft) sandboxOrThirdParty(name, evidence string) (*schema.EnvVar, *EnvDecision, bool) {
	if host, ok := d.sandbox[name]; ok {
		return &schema.EnvVar{Name: name, Sandbox: true},
			newDecision(name, EnvClassSandbox,
				fmt.Sprintf("a test mode key for %s: the engine swaps in a test key at the proxy and refuses a live one", host), evidence), true
	}
	if tp, ok := d.catalog[name]; ok {
		return nil, newDecision(name, EnvClassUnset, d.unsetCredentialWhy(tp.Name, tp), evidence), true
	}
	first := strings.SplitN(name, "_", 2)[0]
	if !isBrowserPublicName(name) && isVendorCredentialName(name, first) {
		return nil, newDecision(name, EnvClassUnset, d.unsetCredentialWhy(titleWord(first), nil), evidence), true
	}
	return nil, nil, false
}

// unsetCredentialWhy says what a third party's variable is left unset for, and
// what the environment does with calls to that party. The mode is the one the
// draft gives the party's host, or blocked when the draft gives it no rule.
func (d *envDraft) unsetCredentialWhy(label string, tp *ThirdParty) string {
	mode := schema.ModeBlock
	if tp != nil {
		for _, host := range tp.Hosts {
			if rule, ok := d.ruleFor(host); ok {
				mode = rule.Mode
				break
			}
		}
	}
	return fmt.Sprintf("%s credential: app copy calls to it are %s, so the application gets no key", label, callsAre(mode))
}

// callsAre finishes the sentence "environment calls to it are ..." for a mode.
//
// The mode's own name used to go there, which read "are block", "are mock" and
// "are allow": the word a manifest spells a rule with is not the words a person
// uses for what happens to a request. The words are af net explain's (modeVerb
// in internal/cli/net.go), so the two commands never describe one rule two ways.
func callsAre(mode schema.Mode) string {
	switch mode {
	case schema.ModeBlock:
		return "blocked"
	case schema.ModeAllow:
		return "allowed through"
	case schema.ModeCapture:
		return "captured into the inbox"
	case schema.ModeMock:
		return "answered from a mock"
	case schema.ModeEmulate:
		return "answered by an emulator inside the app copy"
	case schema.ModeSandbox:
		return "sent to the provider's sandbox"
	case schema.ModeSynth:
		return "answered by a model"
	}
	return "handled as " + string(mode)
}

func (d *envDraft) ruleFor(host string) (schema.EgressRule, bool) {
	if d.m.Egress == nil {
		return schema.EgressRule{}, false
	}
	for _, r := range d.m.Egress.Rules {
		if r.Host == host {
			return r, true
		}
	}
	return schema.EgressRule{}, false
}

// adminOrGenerated handles the two names whose value the draft may choose: the
// admin address, which is a literal and so the only one, and an application's own
// secret, which setup generates.
func (d *envDraft) adminOrGenerated(name, evidence string) (*schema.EnvVar, *EnvDecision, bool) {
	if adminEmailNames[name] {
		if d.admin == "" {
			return nil, newDecision(name, EnvClassUnset,
				"the application lets one address into its admin pages, and no admin test user was drafted, so nothing was set", evidence), true
		}
		return &schema.EnvVar{Name: name, Value: d.admin},
			newDecision(name, EnvClassValue,
				"the application lets only this address into its admin pages, and this is the admin test user's address", evidence), true
	}
	if secrets.Synthesizable(name) {
		return &schema.EnvVar{Name: name},
			newDecision(name, EnvClassGenerated, "a random secret only this application checks; af setup makes one", evidence), true
	}
	return nil, nil, false
}

func newDecision(name, class, why, evidence string) *EnvDecision {
	return &EnvDecision{Name: name, Class: class, Why: why, Evidence: evidence}
}

// isPlatformEnvName reports names the platform sets for the process itself. They
// are noise in a manifest, because nobody supplies them.
func isPlatformEnvName(name string) bool {
	if isNoiseEnvName(name) {
		return true
	}
	if strings.HasPrefix(name, "AF_") || strings.HasPrefix(name, "VERCEL") {
		return true
	}
	return name == "NEXT_PHASE" || strings.HasSuffix(name, "_ENV")
}

// isBrowserPublicName reports names a framework ships to the browser on purpose.
// They are public by design, so they are never a secret, whatever their words.
func isBrowserPublicName(name string) bool {
	for _, prefix := range []string{"NEXT_PUBLIC_", "VITE_", "PUBLIC_", "EXPO_PUBLIC_"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

func setOf(names []string) map[string]bool {
	out := make(map[string]bool, len(names))
	for _, n := range names {
		out[n] = true
	}
	return out
}

// titleWord writes a vendor word the way a reader would: STRIPE becomes Stripe.
func titleWord(word string) string {
	if word == "" {
		return ""
	}
	return strings.ToUpper(word[:1]) + strings.ToLower(word[1:])
}

// genericVendorWords are vendor-sounding words that many applications use for
// their own purposes. They do not name a provider on their own, so a first word
// of this kind is not enough to call a variable a third party credential.
var genericVendorWords = map[string]bool{
	"API": true, "ACCESS": true, "CLIENT": true, "PRIVATE": true, "PUBLIC": true,
	"PASSWORD": true, "PASSWD": true, "URL": true, "URI": true, "DSN": true,
	"HOST": true, "USER": true, "USERNAME": true, "EMAIL": true, "ID": true,
	"WEBHOOK": true, "UPLOAD": true, "OAUTH": true, "DATABASE": true, "DB": true,
	"S3": true, "X": true, "META": true, "EXPO": true,
}

// credentialWords are the words that make a name a credential rather than a
// setting. A name with a vendor first word and none of these is not refused.
var credentialWords = map[string]bool{
	"KEY": true, "SECRET": true, "TOKEN": true, "ID": true, "PASSWORD": true,
	"PASSWD": true, "CREDENTIAL": true, "CREDENTIALS": true, "ENDPOINT": true,
	"AUDIENCE": true, "URL": true, "URI": true,
}

// catalogProviderWords are the first words of every catalog provider's name, so
// that Stripe, SendGrid and Google Cloud are recognised by their first word.
var catalogProviderWords = func() map[string]bool {
	out := map[string]bool{}
	for _, tp := range thirdParties {
		out[strings.ToUpper(strings.Fields(tp.Name)[0])] = true
	}
	return out
}()

// isVendorCredentialName reports whether a name is a vendor's credential: its
// first word is a catalog provider or a non-generic vendor word, and one of its
// words says it is a credential.
func isVendorCredentialName(name, first string) bool {
	vendor := catalogProviderWords[first] || (secrets.IsThirdPartyWord(first) && !genericVendorWords[first])
	if !vendor {
		return false
	}
	for _, word := range strings.Split(name, "_") {
		if credentialWords[word] {
			return true
		}
	}
	return false
}

// Only the application's own local authentication module can establish
// this group. Never infer a login from a password name alone.
func localLogin(project, name string, names map[string]string) bool {
	prefix := strings.ToUpper(strings.ReplaceAll(project, "-", "_")) + "_"
	file := names[name]
	if !strings.Contains("/"+file, "/auth/local/") || !secrets.Synthesizable(prefix+"SECRET") {
		return false
	}
	member := false
	for _, suffix := range []string{"USERNAME", "PASSWORD", "SECRET_KEY"} {
		key := prefix + suffix
		if names[key] != file {
			return false
		}
		member = member || key == name
	}
	return member
}
