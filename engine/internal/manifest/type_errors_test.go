package manifest_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// A value of the wrong type is the second most common manifest mistake after a
// typo, usually a quoted number carried over from a compose file. The decoder
// says "cannot unmarshal !!str `3000` into int", which names neither the key
// nor the fix. These tests hold the problem to the same voice as every other
// manifest error: the path, what was written, and what the key takes.
func TestParse_AValueOfTheWrongTypeNamesItsKeyAndWhatItTakes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		body     string
		line     int
		path     string
		message  string
		hint     string
		mustMiss []string
	}{
		{
			name: "a quoted number",
			body: `
version: 1
name: shop
services:
  - name: web
    port: "3000"
`,
			line:    6,
			path:    "services[0].port",
			message: `"3000" is text, and this key takes a whole number.`,
			hint:    "Write it without quotes: port: 3000",
		},
		{
			name: "a word where a number belongs, nested",
			body: `
version: 1
name: shop
services:
  - name: web
    port: 3000
database:
  golden:
    retain: three
`,
			line:    9,
			path:    "database.golden.retain",
			message: `"three" is text, and this key takes a whole number.`,
		},
		{
			name: "a list where a single value belongs",
			body: `
version: 1
name: shop
services:
  - name: web
    port: 3000
database:
  version: [17]
`,
			line:    8,
			path:    "database.version",
			message: "The value is a list, and this key takes a whole number.",
		},
		{
			name: "a word where true or false belongs",
			body: `
version: 1
name: shop
services:
  - name: web
    port: 3000
auth:
  sandbox: maybe
`,
			line:    8,
			path:    "auth.sandbox",
			message: `"maybe" is text, and this key takes true or false.`,
		},
		{
			name: "a quoted boolean",
			body: `
version: 1
name: shop
services:
  - name: web
    port: 3000
auth:
  sandbox: "true"
`,
			line: 8,
			path: "auth.sandbox",
			hint: "Write it without quotes: sandbox: true",
		},
		{
			name: "a second service, in a flow mapping",
			body: `
version: 1
name: shop
services:
  - name: web
    port: 3000
  - {name: api, port: "8080", replicas: "two"}
`,
			line:    7,
			path:    "services[1].replicas",
			message: `"two" is text, and this key takes a whole number.`,
		},
		{
			// A password is a secret-like key: the problem says what type the
			// key takes and never repeats what was written there.
			name: "a secret-like key never repeats its value",
			body: `
version: 1
name: shop
services:
  - name: web
    port: 3000
auth:
  password: hunter2
`,
			line:     8,
			path:     "auth.password",
			message:  "The value is text, and this key takes a block of keys.",
			mustMiss: []string{"hunter", "hunter2"},
		},
		{
			name: "an env-like key never repeats its value",
			body: `
version: 1
name: shop
services:
  - name: web
    port: 3000
    env: API_TOKEN=s3cr3t
`,
			line:     7,
			path:     "services[0].env",
			message:  "The value is text, and this key takes a list.",
			mustMiss: []string{"API_TOK", "s3cr3t"},
		},
		{
			// A long value under an ordinary key is described by its type. The
			// decoder printed only its first seven characters, and the problem
			// must never repeat more of a value than that.
			name: "a long value is never repeated",
			body: `
version: 1
name: shop
services:
  - name: web
    port: correct-horse-battery-staple
`,
			line:     6,
			path:     "services[0].port",
			message:  "The value is text, and this key takes a whole number.",
			mustMiss: []string{"correct", "battery"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := parse(t, tc.body)
			ps := problems(t, err)
			all := messages(ps)
			var found bool
			for _, p := range ps {
				if p.Path != tc.path {
					continue
				}
				found = true
				require.Equal(t, tc.line, p.Line, "the problem must name the line to edit")
				if tc.message != "" {
					require.Equal(t, tc.message, p.Message)
				}
				if tc.hint != "" {
					require.Equal(t, tc.hint, p.Hint)
				}
			}
			require.True(t, found, "no problem at %s, got:\n%s", tc.path, all)
			for _, jargon := range []string{"!!", "unmarshal", "schema.", " int.", "[]"} {
				require.NotContains(t, all, jargon, "parser wording leaked into the problem")
			}
			for _, secret := range tc.mustMiss {
				require.NotContains(t, all, secret, "a secret-like value was repeated")
				require.NotContains(t, err.Error(), secret)
			}
		})
	}
}

// A wrong type is still refused. The message changes; the strictness does not.
func TestParse_AQuotedNumberIsStillRefused(t *testing.T) {
	t.Parallel()
	_, err := parse(t, strings.Replace(minimal, "port: 3000", `port: "3000"`, 1))
	require.Len(t, problems(t, err), 1)
}

// "Write it without quotes" is offered only when dropping the quotes keeps the
// number that was written. YAML reads a plain 010 as eight, so a quoted "010"
// is described without that hint.
func TestParse_AQuotedNumberWithALeadingZeroIsNotToldToDropItsQuotes(t *testing.T) {
	t.Parallel()
	for _, v := range []string{`"010"`, `"0644"`} {
		_, err := parse(t, strings.Replace(minimal, "port: 3000", "port: "+v, 1))
		ps := problems(t, err)
		require.Len(t, ps, 1)
		require.NotContains(t, ps[0].Hint, "without quotes", "dropping the quotes from %s changes the number", v)
		require.Contains(t, ps[0].Message, "this key takes a whole number")
	}

	// And the plain form really is read differently, which is why.
	var n struct{ Port int }
	require.NoError(t, yaml.Unmarshal([]byte("port: 010"), &n))
	require.Equal(t, 8, n.Port)
}
