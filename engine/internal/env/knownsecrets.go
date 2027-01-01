package env

import (
	"context"
	"encoding/base64"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/antifailure/antifailure/engine/internal/explore"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// learnSecrets tells the redactor every value this run must not repeat, in the
// process that is about to repeat what the application says.
//
// af up looks the project's values up to start the services, and registers them
// as it does. af test, af watch and the MCP server run later, in a process of
// their own, and looked nothing up: a program that printed a secret of the
// project was quoted with it. The passwords made for the test users were
// registered nowhere, so they reached the pull request comment as well.
//
// A value that cannot be read or cannot be recognised is no reason to stop a run,
// and it is a reason to say so. Its name is said and never the value.
func (o *Orchestrator) learnSecrets(ctx context.Context, people []personaDoc) {
	if o.opts.Redactor == nil || o.opts.Manifest == nil {
		return
	}
	o.learning.Lock()
	defer o.learning.Unlock()
	for _, p := range people {
		o.learn("the password of "+p.Name, p.Password)
		o.learn("the second factor of "+p.Name, p.TOTPSecret)
	}
	for name, value := range o.WebhookSecrets() {
		o.learn(name, value)
	}
	if len(o.opts.Manifest.Services) > 0 {
		if value, err := o.cronSecret(); err == nil {
			o.learn("the cron secret", value)
		}
	}
	o.learned.Do(func() {
		chain := o.secretChain()
		for _, name := range declaredSecretNames(o.opts.Manifest) {
			value, _, found, err := chain.Lookup(ctx, name)
			if err != nil {
				o.unreadSecrets = append(o.unreadSecrets, name)
				o.sayUnhidden(name, "could not be read")
				continue
			}
			if found {
				o.learn(name, value.Reveal())
			}
		}
	})
}

// learn registers one value, and the password inside it when it is an address:
// a program prints that by itself as often as the whole address.
func (o *Orchestrator) learn(name, value string) {
	for _, s := range storedForms(value) {
		v := s.text
		// A browser writes the name of a host in small letters, and a key can be a
		// part of that name.
		forms := []string{v}
		if low := strings.ToLower(v); low != v && !strings.ContainsFunc(v, notInAHost) {
			forms = append(forms, low)
		}
		if s.register(o.opts.Redactor) {
			for _, form := range forms[1:] {
				o.opts.Redactor.Register(form)
			}
			continue
		}
		// The redactor refuses what is shorter than twelve characters, because it
		// would find it inside ordinary words. A shorter one is looked for only
		// where it stands by itself.
		if len(v) < shortestHidden || ordinaryWords[strings.ToLower(v)] {
			o.sayUnhidden(name, "is too short or too ordinary a word to be recognised")
			continue
		}
		for _, form := range forms {
			if !slices.Contains(o.short, form) {
				o.short = append(o.short, form)
			}
		}
	}
}

// storedForm is a value to look for, and how it was stored. One that comes from a file or
// from echo ends in a line break that nobody sees, and a program or the code has it
// without one.
type storedForm struct{ text, stored string }

// storedForms are a value and each password in it, without the space around them. One that
// is empty is none.
func storedForms(value string) (out []storedForm) {
	for _, stored := range append([]string{value}, redact.PasswordsIn(strings.TrimSpace(value))...) {
		if text := strings.TrimSpace(stored); text != "" {
			out = append(out, storedForm{text, stored})
		}
	}
	return out
}

// register makes a value known to a redactor, and says if it was long enough. The form in
// which it was stored has the value in it, so it is found too. Only in base64 the two are
// different texts. The stored form itself would take the line break away with it.
func (s storedForm) register(known *redact.Redactor) bool {
	if !known.Register(s.text) {
		return false
	}
	if s.stored != s.text {
		for _, encoding := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
			known.Register(encoding.EncodeToString([]byte(s.stored)))
		}
	}
	return true
}

// notInAHost is a character that no name of a host has.
func notInAHost(r rune) bool {
	return !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_.", r)
}

// sayUnhidden names, once, a value that will not be hidden.
func (o *Orchestrator) sayUnhidden(name, why string) {
	line := name + " " + why + ", so it will not be hidden if the application prints it"
	if o.progress == nil || slices.Contains(o.unhidden, line) {
		return
	}
	o.unhidden = append(o.unhidden, line)
	o.progress(line)
}

const shortestHidden = 4

// ordinaryWords are values that settings have and reports are full of. To hide them
// would take the words "production" and "true" out of every report.
var ordinaryWords = func() map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(`true false none null auto enabled disabled default
		production prod development develop staging preview test testing local localhost
		debug info warn warning error trace verbose json text http https
		postgres postgresql mysql redis admin root user password secret example
		3000 3001 4000 5000 5432 6379 8000 8080 8443 8888 9000`) {
		out[w] = true
	}
	return out
}()

// declaredSecretNames is every name the manifest says is kept somewhere else.
//
// manifest.SecretEnvNames walks the manifest, so a new field that ends in _env
// is in it on the day it is added. It has the names the engine may not hand to a
// check, and a value scoped to one service is stored under a longer one.
func declaredSecretNames(m *schema.Manifest) []string {
	names := manifest.SecretEnvNames(m)
	for _, svc := range m.Services {
		for _, v := range svc.Env {
			if name := v.StoredName(svc.Name); name != "" {
				names = append(names, name)
			}
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// withoutSecrets takes every known value out of what the runner returned, before
// anything else sees it. Here and not where a report is written, because a result
// has many readers: the terminal, the JSON output, the MCP server, the event log
// and the pull request comment. All but the last printed it as it was.
func withoutSecrets[T any](o *Orchestrator, v T) T {
	if o.opts.Redactor == nil {
		return v
	}
	return redact.Copy(v, o.hide, resultAsWritten)
}

// shortSecrets are the values the redactor refused and that can still be hidden.
func (o *Orchestrator) shortSecrets() []string {
	o.learning.Lock()
	defer o.learning.Unlock()
	return slices.Clone(o.short)
}

// withheld says why nothing a service wrote may be quoted, or nothing when it may.
// A value that could not be read here can still be one the service has.
func (o *Orchestrator) withheld() string {
	o.learning.Lock()
	defer o.learning.Unlock()
	const most = 3
	names := strings.Join(o.unreadSecrets[:min(most, len(o.unreadSecrets))], ", ")
	switch more := len(o.unreadSecrets) - most; {
	case names == "":
		return ""
	case more > 0:
		names += fmt.Sprintf(" and %d more", more)
	}
	return "no value could be read for " + names + ", so none could be hidden"
}

// hide is the redactor, and the short values it refuses.
func (o *Orchestrator) hide(text string) string {
	text = o.opts.Redactor.Blob(text)
	for _, v := range o.shortSecrets() {
		text = hideAlone(text, v)
	}
	return text
}

// Hide takes every value this run knows out of text that leaves it.
func (o *Orchestrator) Hide(text string) string { return o.hide(text) }

// hideAlone replaces value where it is not a part of a longer word.
func hideAlone(text, value string) string {
	inWord := func(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }
	var b strings.Builder
	for from := 0; ; {
		i := strings.Index(text[from:], value)
		if i < 0 {
			b.WriteString(text[from:])
			return b.String()
		}
		start, end := from+i, from+i+len(value)
		before, _ := utf8.DecodeLastRuneInString(text[:start])
		after, _ := utf8.DecodeRuneInString(text[end:])
		if inWord(before) || inWord(after) {
			b.WriteString(text[from:end])
		} else {
			b.WriteString(text[from:start] + redact.Marker)
		}
		from = end
	}
}

// resultAsWritten are the fields a program finds something by. The names are in
// the manifest, the words and the times are the runner's own, and the paths are
// files that are opened later. Only the last two hold what the application said.
var resultAsWritten = map[redact.Field]bool{
	{Of: reflect.TypeFor[WorkflowResult](), Name: "Workflow"}:            true,
	{Of: reflect.TypeFor[WorkflowResult](), Name: "Personality"}:         true,
	{Of: reflect.TypeFor[WorkflowResult](), Name: "StartedAt"}:           true,
	{Of: reflect.TypeFor[WorkflowResult](), Name: "FinishedAt"}:          true,
	{Of: reflect.TypeOf(WorkflowResult{}.Outcome), Name: "Verdict"}:      true,
	{Of: reflect.TypeOf(WorkflowResult{}.Outcome), Name: "Cause"}:        true,
	{Of: reflect.TypeOf(WorkflowResult{}.Evidence), Name: "Video"}:       true,
	{Of: reflect.TypeOf(WorkflowResult{}.Evidence), Name: "Trace"}:       true,
	{Of: reflect.TypeOf(WorkflowResult{}.Evidence), Name: "Screenshot"}:  true,
	{Of: reflect.TypeFor[explore.Exploration](), Name: "Name"}:           true,
	{Of: reflect.TypeOf(explore.Exploration{}.Outcome), Name: "Verdict"}: true,
	{Of: reflect.TypeOf(explore.Exploration{}.Outcome), Name: "Cause"}:   true,
	{Of: reflect.TypeFor[explore.EvidenceRecord](), Name: "Video"}:       true,
	{Of: reflect.TypeFor[explore.EvidenceRecord](), Name: "Trace"}:       true,
	// What the application sent, as it sent it. The check that looks for a key in a
	// page reads these two, so cleaned they would hide the very leak it is for. They
	// are never printed: MarshalJSON leaves both out.
	{Of: reflect.TypeFor[explore.EvidenceRecord](), Name: "DOM"}:       true,
	{Of: reflect.TypeFor[explore.EvidenceRecord](), Name: "Responses"}: true,
}
