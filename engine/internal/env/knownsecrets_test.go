package env

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

const (
	plantedKey      = "zq7-made-up-signing-value"
	plantedOptional = "zq8-made-up-optional-value"
	plantedPassword = "Af-made-up-persona!1"
	plantedTOTP     = "MADEUPTOTPSECRETVALUE"
)

// printingRunner stands in for the runner of an older release, which hides
// nothing: it puts all it was given into every text of a result.
func printingRunner(t *testing.T) (runner, got string) {
	t.Helper()
	dir := t.TempDir()
	runner, got = filepath.Join(dir, "runner.mjs"), filepath.Join(dir, "job.json")
	body, err := json.Marshal(got)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(runner, []byte(`import{readFileSync as r,writeFileSync as w}from'node:fs';
const raw=r(0,'utf8');w(`+string(body)+`,raw);
const s='said `+strings.Join([]string{plantedKey, plantedOptional, plantedPassword, plantedTOTP}, " ")+` end';
console.log(JSON.stringify({results:[{workflow:'deploy',outcome:{verdict:'fail',cause:'expectation-not-met',detail:s,reproduction:[s]},steps:[s],evidence:{video:'/a/`+plantedKey+`.webm',console:[s],failed:[s]},startedAt:'x',finishedAt:'y'}],failed:1}));`), 0o600))
	return runner, got
}

type lockedSource struct{}

func (lockedSource) Name() string                             { return "locked" }
func (lockedSource) Available(context.Context) (bool, string) { return true, "" }
func (lockedSource) Lookup(context.Context, string) (secrets.Value, bool, error) {
	return secrets.Value{}, false, errors.New("the store is locked")
}

func leakOrchestrator(t *testing.T, chain *secrets.Chain) *Orchestrator {
	t.Helper()
	no := false
	m := &schema.Manifest{Name: "shop", Services: []schema.Service{{Name: "web", Env: []schema.EnvVar{
		{Name: "SIGNING"}, {Name: "EXTRA", Required: &no}, {Name: "LITERAL", Value: "a-literal-in-the-manifest"},
	}}}}
	o := orchestratorFor(t, t.TempDir(), m)
	o.opts.Redactor, o.opts.Secrets, o.opts.Clock = redact.New(), chain, clock.New()
	return o
}

// af test runs in a process of its own, in which nothing was looked up yet.
func TestAResultNeverHoldsAValueTheRunKnows(t *testing.T) {
	runner, got := printingRunner(t)
	o := leakOrchestrator(t, secrets.NewChain(secrets.NewProvidedSource("test", map[string]string{
		"SIGNING": plantedKey, "EXTRA": plantedOptional,
	})))
	rep, err := o.driveRunner(context.Background(), runnerJob{
		Runner: runner, Artifacts: t.TempDir(), Terminal: []terminalDoc{{Name: "deploy"}},
		Personas: []personaDoc{{Name: "ada", Password: plantedPassword, TOTPSecret: plantedTOTP}},
	})
	require.NoError(t, err)
	require.Len(t, rep.Results, 1)
	r := rep.Results[0]
	texts := append(append(append([]string{r.Outcome.Detail}, r.Outcome.Reproduction...), r.Steps...),
		append(r.Evidence.Console, r.Evidence.Failed...)...)
	require.Len(t, texts, 5)
	for _, text := range texts {
		for _, v := range []string{plantedKey, plantedOptional, plantedPassword, plantedTOTP} {
			require.NotContains(t, text, v)
		}
		require.True(t, strings.HasPrefix(text, "said ") && strings.HasSuffix(text, " end"), text)
	}
	require.Equal(t, "deploy", r.Workflow)
	require.Contains(t, r.Evidence.Video, plantedKey, "a path is opened later, so it stays as it is")

	sent, err := os.ReadFile(got)
	require.NoError(t, err)
	var doc struct{ Secrets []string }
	require.NoError(t, json.Unmarshal(sent, &doc))
	for _, v := range []string{plantedKey, plantedOptional, plantedPassword, plantedTOTP} {
		require.Contains(t, doc.Secrets, v, "the runner hides what it is told")
	}
	require.NotContains(t, doc.Secrets, "a-literal-in-the-manifest")
}

func TestAStoreThatCannotBeReadIsSaidAndStopsNothing(t *testing.T) {
	runner, _ := printingRunner(t)
	o := leakOrchestrator(t, secrets.NewChain(lockedSource{}))
	var said []string
	o.progress = func(s string) { said = append(said, s) }
	_, err := o.driveRunner(context.Background(), runnerJob{Runner: runner, Artifacts: t.TempDir(), Terminal: []terminalDoc{{Name: "deploy"}}})
	require.NoError(t, err)
	require.Contains(t, strings.Join(said, "\n"), "SIGNING could not be read")
}

// fillEnvFields sets every field whose key ends in _env, however deep, and
// returns the keys it met.
func fillEnvFields(v reflect.Value, path string, seen map[reflect.Type]int, met map[string]string) {
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() {
			v.Set(reflect.New(v.Type().Elem()))
		}
		fillEnvFields(v.Elem(), path, seen, met)
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fillEnvFields(v.Index(0), path, seen, met)
	case reflect.Map:
		if v.Type().Key().Kind() == reflect.String {
			e := reflect.New(v.Type().Elem()).Elem()
			fillEnvFields(e, path, seen, met)
			v.Set(reflect.MakeMap(v.Type()))
			v.SetMapIndex(reflect.ValueOf("k").Convert(v.Type().Key()), e)
		}
	case reflect.Struct:
		if seen[v.Type()] > 0 {
			return
		}
		seen[v.Type()]++
		defer func() { seen[v.Type()]-- }()
		for i := range v.NumField() {
			f := v.Type().Field(i)
			key, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if !f.IsExported() {
				continue
			}
			at := path + "." + key
			if strings.HasSuffix(key, "_env") && f.Type.Kind() == reflect.String {
				met[at] = strings.ToUpper(strings.NewReplacer(".", "_").Replace(at[1:]))
				v.Field(i).SetString(met[at])
				continue
			}
			fillEnvFields(v.Field(i), at, seen, met)
		}
	}
}

// The list is read from the manifest's own types and compared with the schema,
// so a field that names a secret cannot be added and forgotten here.
func TestEveryFieldThatNamesASecretIsLookedUp(t *testing.T) {
	m := &schema.Manifest{}
	met := map[string]string{}
	fillEnvFields(reflect.ValueOf(m).Elem(), "", map[reflect.Type]int{}, met)
	names := declaredSecretNames(m)
	keys := map[string]bool{}
	for at, name := range met {
		require.Contains(t, names, name, "%s names a secret that nobody looks up", at)
		keys[at[strings.LastIndex(at, ".")+1:]] = true
	}

	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "schemas", "manifest.v1.json"))
	require.NoError(t, err)
	var doc any
	require.NoError(t, json.Unmarshal(raw, &doc))
	inSchema := map[string]bool{}
	var walk func(any)
	walk = func(n any) {
		switch x := n.(type) {
		case map[string]any:
			if props, ok := x["properties"].(map[string]any); ok {
				for k := range props {
					if strings.HasSuffix(k, "_env") {
						inSchema[k] = true
					}
				}
			}
			for _, e := range x {
				walk(e)
			}
		case []any:
			for _, e := range x {
				walk(e)
			}
		}
	}
	walk(doc)
	require.Equal(t, map[string]bool{"source_url_env": true, "url_env": true, "api_key_env": true, "token_env": true}, inSchema)
	require.Equal(t, inSchema, keys, "the schema and the types name the same fields")
	require.GreaterOrEqual(t, len(met), 5, "source_url_env stands under the database and under a datastore")
}

func TestDeclaredNamesHoldWhatIsStoredForOneServiceAndASandboxCredential(t *testing.T) {
	m := &schema.Manifest{
		Services: []schema.Service{{Name: "web", Env: []schema.EnvVar{{Name: "DSN", Scope: schema.ScopeService}, {Name: "A", From: "B"}}}},
		Egress:   &schema.Egress{Rules: []schema.EgressRule{{Host: "x", Credential: "SANDBOX_KEY"}}},
	}
	for _, want := range []string{schema.ScopedName("web", "DSN"), "B", "SANDBOX_KEY"} {
		require.Contains(t, declaredSecretNames(m), want)
	}
}

func TestShortValuesAndPasswordsInsideAddressesAreHiddenOrNamed(t *testing.T) {
	o := leakOrchestrator(t, secrets.NewChain())
	var said []string
	o.progress = func(s string) { said = append(said, s) }
	o.learn("DSN", "postgres://app:Lo%40ng-made-up-pw@db.internal:5432/orders")
	o.learn("SHORT_DSN", "host=db password='Kq7v+2x' user=app")
	o.learn("PIN", "8k2q")
	o.learn("NODE_ENV", "production")
	o.learn("TINY", "x7")
	o.learn("TINY", "x7")

	got := o.hide("a Lo%40ng-made-up-pw b Lo@ng-made-up-pw c Kq7v+2x d 8k2q, e 8k2qq f production g")
	require.Equal(t, "a [redacted] b [redacted] c [redacted] d [redacted], e 8k2qq f production g", got)
	require.ElementsMatch(t, []string{"Kq7v+2x", "8k2q"}, o.shortSecrets())

	// One that was stored with a line break behind it is found without one, and the line
	// break stays.
	stored := leakOrchestrator(t, secrets.NewChain())
	stored.learn("DSN", "postgres://app:Lo%40ng-made-up-pw@db.internal:5432/orders\r\n")
	require.Equal(t, "b [redacted]\nc", stored.hide("b Lo@ng-made-up-pw\nc"))

	body, err := o.runnerDocument(jobDocument{Terminal: []terminalDoc{{Name: "t"}}})
	require.NoError(t, err)
	var doc struct {
		Short []string `json:"short_secrets"`
	}
	require.NoError(t, json.Unmarshal(body, &doc))
	require.ElementsMatch(t, []string{"Kq7v+2x", "8k2q"}, doc.Short)

	require.Len(t, said, 2, "each is named once: %v", said)
	require.Contains(t, said[0], "NODE_ENV is too short or too ordinary")
	require.Contains(t, said[1], "TINY is too short or too ordinary")
	require.NotContains(t, strings.Join(said, " "), "x7")
	require.NotContains(t, strings.Join(said, " "), "production")
}

// The check for a key that reached the browser reads what the application sent. If
// that were cleaned first, an application that leaks its key would pass.
func TestWhatTheApplicationSentStaysAsItIsForTheKeyCheckAndIsNeverPrinted(t *testing.T) {
	const live = "sk_" + "live_51MadeUpMadeUpMadeUp0000"
	o := leakOrchestrator(t, secrets.NewChain(secrets.NewProvidedSource("test", map[string]string{"SIGNING": plantedKey})))
	o.learnSecrets(context.Background(), nil)
	sent := []string{`{"key":"` + live + `","other":"` + plantedKey + `"}`}
	raw, err := json.Marshal(map[string]any{"explorations": []any{map[string]any{
		"name": "goal", "outcome": map[string]any{"verdict": "pass", "detail": "said " + plantedKey},
		"visited":  []string{"/orders/" + plantedKey + "/edit"},
		"evidence": map[string]any{"dom": sent, "responses": sent, "console": sent},
	}}})
	require.NoError(t, err)
	rep, err := o.explored(context.Background(), raw)
	require.NoError(t, err)
	require.Len(t, rep.Explorations, 1)
	x := rep.Explorations[0]
	require.Equal(t, sent, x.Evidence.DOM)
	require.Equal(t, sent, x.Evidence.Responses)
	require.NotContains(t, x.Outcome.Detail, plantedKey)
	out, err := json.Marshal(rep)
	require.NoError(t, err)
	require.NotContains(t, string(out), plantedKey)
	require.NotContains(t, string(out), live)
}

// A page can ask for a host whose name holds a key, and the report names that host.
func TestASecretInTheNameOfARefusedHostIsNotPrinted(t *testing.T) {
	// A browser writes the host in small letters, whatever the key looks like.
	for name, key := range map[string]string{"as it is": plantedKey, "in small letters": "Zq9-Made-Up-Mixed-Value", "short and in small letters": "Zq9Mk7Xv"} {
		t.Run(name, func(t *testing.T) { refusedHostHolds(t, key) })
	}
}

func refusedHostHolds(t *testing.T, key string) {
	t.Helper()
	o := leakOrchestrator(t, secrets.NewChain(secrets.NewProvidedSource("test", map[string]string{"SIGNING": key})))
	o.learnSecrets(context.Background(), nil)
	seen := strings.ToLower(key)
	host := seen + ".intake.example.test"
	o.readDecisions = func(context.Context, int) ([]local.Decision, error) {
		return []local.Decision{refusedBy(host, "")}, nil
	}
	asked := RefusedRequest{Host: host, Port: 443, Kind: "document", Needed: "yes"}
	filed, err := json.Marshal(map[string]any{
		"gate":         map[string]any{"used": true, "refused": map[string]any{"explore-look": []RefusedRequest{asked}, "flow": []RefusedRequest{asked}}},
		"explorations": []any{map[string]any{"name": "look", "outcome": map[string]any{"verdict": "pass"}}},
	})
	require.NoError(t, err)
	o.browser.answered("", true, filed)

	rep, err := o.explored(context.Background(), filed)
	require.NoError(t, err)
	require.Regexp(t, "^The setup has a gap", rep.Explorations[0].Outcome.Detail, "the control: the host is spoken of")
	require.NotContains(t, rep.Explorations[0].Outcome.Detail, seen)

	report := ended("fail", "expectation-not-met", asked)
	o.explainAndHide(context.Background(), "", report)
	require.Regexp(t, "^The setup has a gap", report.Results[0].Outcome.Detail, "the control: the host is spoken of")
	whole, err := json.Marshal(report)
	require.NoError(t, err)
	require.NotContains(t, string(whole), seen, "not in the list of refused hosts either")
}
