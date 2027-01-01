package masking_test

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

// What has to stay in a JSON value, for each of the rules that rewrite in place.
// Every @ stands for a letter or a digit that was replaced.
func TestInPlaceTransforms_JSONStaysJSON(t *testing.T) {
	t.Parallel()
	for _, transform := range []string{"phone", "string_fpe", "postcode"} {
		for _, in := range []string{
			`{"home": "+14155550132", "fax": null}`,
			`{"home":{"number":"(415) 555-0132","verified":true,"old":false}}`,
			` [ "07700 900123" , null , {"home_phone-No":"0770"} ] `,
			`{"PhoneNumber":"415 555 0132","WorkFax":"0770"}`,
			`["{\"home\":\"\\u0041\u0422\"}"]`, `["say \"0770\" \\ \n\t", "\u0422\u0438\u043b\u044c\u0434\u0430"]`,
			`{"line1":"0770","oauth2_id":"x","maxRetries":3}`, `{}`, `[]`, `{"home":""}`, `[[],{}]`, `{"count":-120.50e+3,"total":0,"number":14155550132}`,
		} {
			got := apply(t, transform, col("users", "phones"), in)
			require.True(t, json.Valid([]byte(got)), "%s of %s is %s", transform, in, got)
			if !strings.ContainsFunc(in, notASCII) {
				require.False(t, strings.ContainsFunc(got, notASCII), "the column may not hold it: %s", got)
			}
			require.LessOrEqual(t, utf8.RuneCountInString(got), utf8.RuneCountInString(in), "it has to fit into the column")
			var before, after any
			require.NoError(t, json.Unmarshal([]byte(in), &before))
			require.NoError(t, json.Unmarshal([]byte(got), &after))
			require.Equal(t, shapeOf(before), shapeOf(after), "%s of %s is %s", transform, in, got)
			require.Equal(t, got, apply(t, transform, col("users", "phones"), in))
		}
	}
}

func notASCII(r rune) bool { return r > unicode.MaxASCII }

// shapeOf is a value with every string and number taken out.
func shapeOf(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, e := range v {
			out[k] = shapeOf(e)
		}
		return out
	case []any:
		out := []any{}
		for _, e := range v {
			out = append(out, shapeOf(e))
		}
		return out
	case string:
		return "text"
	case float64:
		return "number"
	}
	return v
}

func TestInPlaceTransforms_WhatJSONHoldsIsReplaced(t *testing.T) {
	t.Parallel()
	for _, transform := range []string{"phone", "string_fpe", "postcode"} {
		for in, gone := range map[string][]string{
			`{"home":"Tilda 07700 900123"}`:            {"Tilda", "900123"},
			`{"home":{"who":["Тильда"]}}`:              {"Тильда"},
			`["\u0422\u0438\u043b\u044c\u0434\u0430"]`: {"Тильда", `\u0422`},
			`{"home":"tilda"}`:                         {"tilda"},
			`{"home":7700900123}`:                      {"7700900123"},
			`{"Tilda":"0770"}`:                         {"Tilda"},
			`{"Tilda Quennel":"0770"}`:                 {"Tilda", "Quennel"},
			`{"07700900123":true}`:                     {"07700900123"},
			`{"user_83921":true}`:                      {"83921"},
			`{"тильда":true}`:                          {"тильда"},
			`{"home_тильда":true}`:                     {"тильда"},
			`{"tilda":"0770"}`:                         {"tilda"},
			`{"tilda-quennel":true}`:                   {"tilda", "quennel"},
			`{"tilda_quennel":true}`:                   {"tilda", "quennel"},
			`{"tildaQuennel904173":true}`:              {"tilda", "Quennel", "904173"},
			`{"tilda@example.test":true}`:              {"tilda", "example.test"},
			`{"a8f3e9c1d7":true}`:                      {"a8f3e9c1d7"},
			`{"12 rose street":true}`:                  {"12 rose", "street"},
			`{"12-home-street":true}`:                  {"12-home"},
			`{"max":true}`:                             {"max"},
			`{"page":{"Price":1}}`:                     {"page", "Price"},
			`{"max_page":true}`:                        {"max_page"},
			`{"page_street":true}`:                     {"page_street"},
			`{"home":{"home tilda":1}}`:                {"tilda"},
			`["{\"home\":\"Tilda\"}"]`:                 {"Tilda"},
			`{"per":1,"list_price":2}`:                 {"per", "list_price"},
			// The inner text is written again and gets shorter.
			`["{\"home\":\"\\/\\/\\/\\u0041\\u0041 415-555-0132\"}"]`: {"415-555", "0132", "AA"},
		} {
			got := apply(t, transform, col("users", "phones"), in)
			require.True(t, json.Valid([]byte(got)), got)
			for _, g := range gone {
				require.NotContains(t, got, g, "%s of %s", transform, in)
			}
		}
	}
}

// The same number has one replacement, in JSON and in a column of its own.
func TestInPlaceTransforms_AStringInJSONJoinsWithAColumn(t *testing.T) {
	t.Parallel()
	for _, transform := range []string{"phone", "string_fpe", "postcode"} {
		alone := apply(t, transform, col("users", "phones"), "07700 900123")
		require.Equal(t, `{"home":"`+alone+`"}`, apply(t, transform, col("users", "phones"), `{"home":"07700 900123"}`))
	}
}

// What only begins like JSON is an ordinary value.
func TestInPlaceTransforms_NearlyJSONIsAnOrdinaryValue(t *testing.T) {
	t.Parallel()
	for _, in := range []string{`{"home":"Tilda"`, `[Tilda] 0770`, `{Tilda}`, `"Tilda"`} {
		require.NotContains(t, apply(t, "phone", col("users", "phones"), in), "Tilda")
	}
}

// An ordinary settings object is made of the words that fields are named with.
func TestInPlaceTransforms_SettingsKeepTheirKeys(t *testing.T) {
	t.Parallel()
	in := `{"theme":"dark","emailNotifications":true,"items_per_page":25,"max_retries":3,"timezone":"UTC",` +
		`"address":{"line1":"0770","postalCode":"AB1","country_code":"GB"},"redirect-url":"x","unitPrice":1,"last_login_at":null}`
	keys := regexp.MustCompile(`"[A-Za-z0-9_-]+":`)
	for _, transform := range []string{"phone", "string_fpe", "postcode"} {
		got := apply(t, transform, col("users", "settings"), in)
		require.Equal(t, keys.FindAllString(in, -1), keys.FindAllString(got, -1), transform)
		require.NotContains(t, got, "0770")
	}
}

// A field that nothing reads would leave its author thinking that the keys stay.
func TestKeepKeys_IsRefusedWhereItDoesNothing(t *testing.T) {
	t.Parallel()
	for transform, ok := range map[string]bool{"phone": true, "string_fpe": true, "postcode": true, "each:phone": true, "email": false, "empty_json": false} {
		_, err := masking.NewRuleSet([]masking.Rule{{Column: "x", Transform: transform, Why: "decided", KeepKeys: true}})
		if ok {
			require.NoError(t, err, transform)
		} else {
			require.ErrorContains(t, err, "keep_keys", transform)
		}
	}
}
