package redact_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/redact"
)

// This table runs every grouped pattern rule, the PEM rule, and the exact
// registered-value path through the same layouts. A layout is one way a
// secret can sit in text: on its key's line, on the line after its key, under
// a YAML parent, behind another key, padded, in a 3 MiB file, or across the
// 1 MiB line window.
//
// A rule with no sample fails the test with "no layout sample for rule X", so
// a rule added later cannot go untested by accident. A cell that cannot
// meaningfully hold a rule is skipped with its reason recorded in the table.
//
// Every planted value is built at run time from pieces and holds no secret
// keyword, so the only thing that can remove it is the rule under test.

// exactPath names the exact registered-value path, which is not a rule.
const exactPath = "exact-registered-value"

// plantedValue returns the value a rule must remove. It is unique to tag.
func plantedValue(tag string) string {
	return strings.Join([]string{"qzv", tag, "7lpw", "3rqk", "9mtz"}, "")
}

// plantedID is the identifier half of an id:secret pair. It is twelve
// characters, so the secret assignment rule can capture it.
func plantedID() string {
	return strings.Join([]string{"idq", "7rtb", "n4kz", "9"}, "")
}

// pemBlock returns a PEM private key whose body is body.
func pemBlock(body string) string {
	return "-----BEGIN RSA PRIVATE KEY-----\n" + body + "\n-----END RSA PRIVATE KEY-----"
}

// bigFile returns text inside a file of about 3 MiB of short ordinary lines.
func bigFile(text string) string {
	var b strings.Builder
	for i := 0; b.Len() < 3<<20; i++ {
		fmt.Fprintf(&b, "step %d: copied an ordinary file line\n", i)
	}
	b.WriteString(text)
	b.WriteString("\ntail\n")
	return b.String()
}

// padBefore inserts filler before the first v in text, so that v starts at
// column col of its own line. A line of more than 1 MiB is withheld by Blob.
func padBefore(text, v string, col int) string {
	i := strings.Index(text, v)
	lineStart := strings.LastIndex(text[:i], "\n") + 1
	return text[:i] + strings.Repeat("a", col-(i-lineStart)) + text[i:]
}

// layout is one way a value can sit in text. A layout with generic set is
// built from the rule's one-line form. Any other layout needs a cell in the
// rule's table.
type layout struct {
	name    string
	generic func(text, v string) string
	// noString is why String is not run for this layout. Empty means it is.
	noString string
}

var layouts = []layout{
	{name: "same-line", generic: func(text, _ string) string { return text }},
	{name: "value-next-line"},
	{name: "nested-yaml"},
	{name: "chained-colon"},
	{name: "chained-equals"},
	{name: "padded-value"},
	{name: "id-colon-secret"},
	{name: "pem-alone"},
	{name: "pem-inside-lines"},
	{
		name:     "value-in-3mib-file",
		generic:  func(text, _ string) string { return bigFile(text) },
		noString: "String cuts input at 1 MiB and never sees this layout; Blob is the function under test",
	},
	{
		name:     "line-over-1mib",
		generic:  func(text, v string) string { return padBefore(text, v, 1<<20+64) },
		noString: "the line is past the 1 MiB window; String cuts it there, Blob withholds it",
	},
	{
		name:     "straddles-1mib-offset",
		generic:  func(text, v string) string { return padBefore(text, v, 1<<20-len(v)/2) },
		noString: "the value straddles the 1 MiB window; String cuts it there, Blob withholds the line",
	},
}

// sample describes one rule's values in each layout.
type sample struct {
	tag string
	// registers is true for the exact path, which must register the value
	// before redaction. Pattern rules never register, so that they are tested
	// on their own.
	registers bool
	// same is the one-line form, used by every generic layout.
	same func(v string) string
	// forms holds the specific layouts the rule can take.
	forms map[string]func(v string) string
	// skips holds the specific layouts the rule cannot take, each with a
	// reason.
	skips map[string]string
}

// skipPEM is the skip set for every rule that is not the PEM rule.
func skipPEM(reason string) map[string]string {
	return map[string]string{
		"pem-alone":        reason,
		"pem-inside-lines": reason,
	}
}

const notPEM = "the PEM rule matches a whole private key block; this rule has no such form"

var samples = map[string]sample{
	"secret-assignment": {
		tag:  "sa",
		same: func(v string) string { return "db_password=" + v },
		forms: map[string]func(string) string{
			"value-next-line": func(v string) string { return "db_password=\n" + v },
			"nested-yaml":     func(v string) string { return "secrets:\n  db_password:\n    " + v },
			"chained-colon":   func(v string) string { return "db_password:\nclient_secret:\n" + v },
			"chained-equals":  func(v string) string { return "DB_PASSWORD=\nCLIENT_SECRET=\n" + v },
			"padded-value":    func(v string) string { return "db_password:\n" + v + "==" },
			"id-colon-secret": func(v string) string { return "db_password:\n" + plantedID() + ":" + v },
		},
		skips: skipPEM(notPEM),
	},
	"api-key-header": {
		tag:  "ak",
		same: func(v string) string { return "api_key: " + v },
		forms: map[string]func(string) string{
			"value-next-line": func(v string) string { return "api_key:\n" + v },
			"nested-yaml":     func(v string) string { return "auth:\n  api_key:\n    " + v },
			"chained-colon":   func(v string) string { return "api_key:\nclient_secret:\n" + v },
			"chained-equals":  func(v string) string { return "API_KEY=\nCLIENT_SECRET=\n" + v },
			"padded-value":    func(v string) string { return "api_key:\n" + v + "==" },
			"id-colon-secret": func(v string) string { return "api_key:\n" + plantedID() + ":" + v },
		},
		skips: skipPEM(notPEM),
	},
	"authorization-header": {
		tag:  "au",
		same: func(v string) string { return "Authorization: Bearer " + v },
		forms: map[string]func(string) string{
			"value-next-line": func(v string) string { return "Authorization:\nBearer " + v },
			"nested-yaml":     func(v string) string { return "headers:\n  Authorization:\n    Bearer " + v },
			"padded-value":    func(v string) string { return "Authorization:\nBearer " + v + "==" },
			"id-colon-secret": func(v string) string { return "Authorization:\nBasic " + plantedID() + ":" + v },
		},
		skips: withPEM(map[string]string{
			"chained-colon":  "the scheme word sits between the key and the value, so there is no second key to chain",
			"chained-equals": "the scheme word sits between the key and the value, so there is no second key to chain",
		}),
	},
	"url-password": {
		tag:  "up",
		same: func(v string) string { return "postgres://app_user:" + v + "@db.internal/app" },
		forms: map[string]func(string) string{
			"padded-value":    func(v string) string { return "postgres://app_user:" + v + "==@db.internal/app" },
			"id-colon-secret": func(v string) string { return "postgres://app_user:" + plantedID() + ":" + v + "@db.internal/app" },
		},
		skips: withPEM(map[string]string{
			"value-next-line": "the pattern excludes whitespace, so a URL password cannot cross a line break",
			"nested-yaml":     "the password sits inside a URL, so there is no key line to nest under",
			"chained-colon":   "the password sits inside a URL, so there is no key line to chain",
			"chained-equals":  "the password sits inside a URL, so there is no key line to chain",
		}),
	},
	"libpq-password": {
		tag:  "lp",
		same: func(v string) string { return "password=" + v },
		forms: map[string]func(string) string{
			"value-next-line": func(v string) string { return "password=\n" + v },
			"nested-yaml":     func(v string) string { return "conn:\n  password=\n    " + v },
			"chained-equals":  func(v string) string { return "password=\ntoken=\n" + v },
			"padded-value":    func(v string) string { return "password=\n" + v + "==" },
			"id-colon-secret": func(v string) string { return "password=\n" + plantedID() + ":" + v },
		},
		skips: withPEM(map[string]string{
			"chained-colon": "the libpq form takes an equals sign only, so the colon form does not apply",
		}),
	},
	"pem-block": {
		tag: "pm",
		same: func(v string) string {
			return "-----BEGIN RSA PRIVATE KEY----- " + v + " -----END RSA PRIVATE KEY-----"
		},
		forms: map[string]func(string) string{
			"nested-yaml":      func(v string) string { return "secrets:\n  private_key: |\n    " + pemBlock(v) },
			"padded-value":     func(v string) string { return pemBlock(v + "==") },
			"pem-alone":        pemBlock,
			"pem-inside-lines": func(v string) string { return "before the key\n" + pemBlock(v) + "\nafter the key" },
		},
		skips: map[string]string{
			"value-next-line": "the PEM block is the value; the pem-alone layout puts it on its own lines",
			"chained-colon":   "a PEM block has no key line of its own; its header names the value",
			"chained-equals":  "a PEM block has no key line of its own; its header names the value",
			"id-colon-secret": "a PEM body has no id and secret pair",
		},
	},
	exactPath: {
		tag:       "ex",
		registers: true,
		same:      func(v string) string { return "note " + v + " end" },
		forms: map[string]func(string) string{
			"value-next-line": func(v string) string { return "key:\n" + v },
			"nested-yaml":     func(v string) string { return "a:\n  b:\n    " + v },
			"chained-colon":   func(v string) string { return "key1:\nkey2:\n" + v },
			"chained-equals":  func(v string) string { return "KEY1=\nKEY2=\n" + v },
			"padded-value":    func(v string) string { return v + "==" },
			"id-colon-secret": func(v string) string { return "key:\n" + plantedID() + ":" + v },
			"pem-alone":       pemBlock,
			"pem-inside-lines": func(v string) string {
				return "before the key\n" + pemBlock(v) + "\nafter the key"
			},
		},
	},
}

// withPEM adds the PEM skips to a skip set that is not the PEM rule's.
func withPEM(m map[string]string) map[string]string {
	for k, v := range skipPEM(notPEM) {
		m[k] = v
	}
	return m
}

// TestLayouts_EveryRuleRemovesItsValueInEveryLayout runs each grouped rule,
// the PEM rule, and the exact path through every layout, under Blob and
// under String where String sees the whole layout.
func TestLayouts_EveryRuleRemovesItsValueInEveryLayout(t *testing.T) {
	covered := map[string]bool{}
	for _, rule := range redact.DefaultRules() {
		if rule.Group == 0 && rule.Name != "pem-block" {
			continue
		}
		s, ok := samples[rule.Name]
		if !ok {
			t.Fatalf("no layout sample for rule %s", rule.Name)
		}
		covered[rule.Name] = true
		runSample(t, rule.Name, s)
	}
	runSample(t, exactPath, samples[exactPath])
	covered[exactPath] = true
	for name := range samples {
		if !covered[name] {
			t.Fatalf("layout sample %s matches no grouped or PEM rule in DefaultRules", name)
		}
	}
}

func runSample(t *testing.T, name string, s sample) {
	t.Helper()
	if s.same == nil {
		t.Fatalf("layout sample for %s has no one-line form", name)
	}
	v := plantedValue(s.tag)
	for _, lay := range layouts {
		t.Run(name+"/"+lay.name, func(t *testing.T) {
			var text string
			switch {
			case lay.generic != nil:
				text = lay.generic(s.same(v), v)
			default:
				if reason, skipped := s.skips[lay.name]; skipped {
					t.Skip(reason)
				}
				f, ok := s.forms[lay.name]
				if !ok {
					t.Fatalf("no layout cell for rule %s, layout %s", name, lay.name)
				}
				text = f(v)
			}

			r := redact.New()
			if s.registers {
				require.True(t, r.Register(v), "the planted value must be long enough to register")
			}
			require.NotContains(t, r.Blob(text), v, "Blob left the value in place")

			t.Run("String", func(t *testing.T) {
				if lay.noString != "" {
					t.Skip(lay.noString)
				}
				require.NotContains(t, r.String(text), v, "String left the value in place")
			})
		})
	}
}
