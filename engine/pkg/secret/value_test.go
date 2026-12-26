package secret

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

// A password holding characters that JSON encoders write as escapes (a quote,
// a backslash, an ampersand, angle brackets) is read back as those characters,
// so the Value holds exactly the password that was set.
func TestValueUnmarshalJSONDecodesTheStringItWasGiven(t *testing.T) {
	for _, c := range []struct{ name, password string }{
		{"a quote and a backslash", `Kq7"Wd\9zL`},
		{"an ampersand and angle brackets", "Tm4&Rx<8>Vn"},
		{"a tab and a newline", "Hd2\tPw\n6Zc"},
		{"a character outside ASCII", "Zr5\u00e9Lk\u20ac9"},
		{"nothing an encoder rewrites", "plain-Value-0193"},
	} {
		t.Run(c.name, func(t *testing.T) {
			body, err := json.Marshal(map[string]string{"db_pass": c.password})
			require.NoError(t, err)

			var got struct {
				DBPass Value `json:"db_pass"`
			}
			require.NoError(t, json.Unmarshal(body, &got))
			require.Equal(t, c.password, got.DBPass.Reveal())
		})
	}
}

// A null password leaves the Value zero, so a caller checking for a missing
// credential sees it missing.
func TestValueUnmarshalJSONLeavesANullEmpty(t *testing.T) {
	var got struct {
		DBPass Value `json:"db_pass"`
	}
	require.NoError(t, json.Unmarshal([]byte(`{"db_pass":null}`), &got))
	require.True(t, got.DBPass.IsZero(), "a null password leaves the Value empty, not %d bytes long", got.DBPass.Len())
}

// What is not a JSON string is still taken as it is written, which is what a
// caller handing over a bare token has always got.
func TestValueUnmarshalJSONStillTakesABareTokenVerbatim(t *testing.T) {
	var bare Value
	require.NoError(t, bare.UnmarshalJSON([]byte(`abc`)))
	require.Equal(t, "abc", bare.Reveal())

	// Quoted, and not a string a decoder accepts: the quotes go and nothing
	// else is changed.
	var broken Value
	require.NoError(t, broken.UnmarshalJSON([]byte(`"a\qb"`)))
	require.Equal(t, `a\qb`, broken.Reveal())
}
