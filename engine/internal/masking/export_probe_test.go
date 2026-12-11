package masking

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestProbeInputs_Properties(t *testing.T) {
	inputs := ProbeInputs()

	// Between 8 and 400 entries.
	require.GreaterOrEqual(t, len(inputs), 8)
	require.LessOrEqual(t, len(inputs), 400)

	// No duplicates.
	seen := map[string]bool{}
	for _, s := range inputs {
		require.NotNil(t, s, "no nil entries in probe inputs")
		require.False(t, seen[*s], "duplicate input: %s", *s)
		seen[*s] = true
	}

	// At least one string of length 1.
	hasLen1 := false
	for _, s := range inputs {
		if len(*s) == 1 {
			hasLen1 = true
			break
		}
	}
	require.True(t, hasLen1, "at least one string of length 1")

	// At least one string of length 200 or more.
	hasLen200 := false
	for _, s := range inputs {
		if len(*s) >= 200 {
			hasLen200 = true
			break
		}
	}
	require.True(t, hasLen200, "at least one string of length 200 or more")

	// At least one string with uppercase.
	hasUpper := false
	for _, s := range inputs {
		for _, r := range *s {
			if r >= 'A' && r <= 'Z' {
				hasUpper = true
				break
			}
		}
		if hasUpper {
			break
		}
	}
	require.True(t, hasUpper, "at least one string with uppercase")

	// At least one string that is all lowercase letters and digits.
	hasLowerDigits := false
	for _, s := range inputs {
		allLowerDigits := true
		for _, r := range *s {
			if r < 'a' || r > 'z' {
				if r < '0' || r > '9' {
					allLowerDigits = false
					break
				}
			}
		}
		if allLowerDigits && len(*s) > 0 {
			hasLowerDigits = true
			break
		}
	}
	require.True(t, hasLowerDigits, "at least one string that is all lowercase letters and digits")

	// At least one string with underscore or hyphen.
	hasSep := false
	for _, s := range inputs {
		for _, r := range *s {
			if r == '_' || r == '-' {
				hasSep = true
				break
			}
		}
		if hasSep {
			break
		}
	}
	require.True(t, hasSep, "at least one string with underscore or hyphen")

	// Lowercase versions of fixed shapes that contained capitals are included.
	hasJohnSmithLower := false
	for _, s := range inputs {
		if *s == "john smith" {
			hasJohnSmithLower = true
			break
		}
	}
	require.True(t, hasJohnSmithLower, "lowercase version of 'John Smith' should be included")

	// New shapes from extended synthetic inputs.
	hasDigitString := false
	hasDomain := false
	hasSlug := false
	hasDate := false
	hasIP := false
	hasHex32 := false
	hasUUID := false
	hasBool := false
	hasPath := false
	hasEmail := false
	hasJSONObject := false
	for _, s := range inputs {
		val := *s
		if val == "1234" || val == "0000" || val == "9999" {
			hasDigitString = true
		}
		if val == "example.com" || val == "sub.example.co.uk" {
			hasDomain = true
		}
		if val == "my-slug-1" || val == "snake_case_key" {
			hasSlug = true
		}
		if val == "2026-01-02" || val == "2026-01-02T03:04:05Z" {
			hasDate = true
		}
		if val == "192.168.0.1" || val == "::1" {
			hasIP = true
		}
		if val == "0123456789abcdef0123456789abcdef" {
			hasHex32 = true
		}
		if val == "550e8400-e29b-41d4-a716-446655440000" {
			hasUUID = true
		}
		if val == "true" || val == "false" || val == "t" || val == "f" {
			hasBool = true
		}
		if val == "/" || val == "/a/b/c" {
			hasPath = true
		}
		if val == "a@b.test" || val == "jane.doe@example.com" {
			hasEmail = true
		}
		if val == "{}" || val == "{\"a\": 1}" {
			hasJSONObject = true
		}
	}
	require.True(t, hasDigitString, "digit strings like 1234 should be included")
	require.True(t, hasDomain, "lowercase domains should be included")
	require.True(t, hasSlug, "slugs and keys should be included")
	require.True(t, hasDate, "ISO dates and timestamps should be included")
	require.True(t, hasIP, "IPs should be included")
	require.True(t, hasHex32, "32-char hex strings should be included")
	require.True(t, hasUUID, "lowercase UUID should be included")
	require.True(t, hasBool, "boolean strings should be included")
	require.True(t, hasPath, "paths should be included")
	require.True(t, hasEmail, "lowercase emails should be included")
	require.True(t, hasJSONObject, "valid JSON documents should be included")
}

func TestCheckCandidates_UniqueTextExcludesFreeText(t *testing.T) {
	a := Assignment{
		Column:    ColumnInfo{Name: "email", Type: "text", Nullable: false, Unique: true},
		Transform: "email",
	}
	cc := ColumnInfo{Name: "email", Type: "text", Nullable: false, Unique: true}

	candidates := CheckCandidates(a, cc)
	// free_text does not preserve uniqueness, so it should be excluded.
	require.NotContains(t, candidates, "free_text")
	// hash_hex preserves uniqueness, so it should be kept.
	require.Contains(t, candidates, "hash_hex")
}

func TestCheckCandidates_NotNullExcludesNullify(t *testing.T) {
	a := Assignment{
		Column:    ColumnInfo{Name: "body", Type: "text", Nullable: false},
		Transform: "free_text",
	}
	cc := ColumnInfo{Name: "body", Type: "text", Nullable: false}

	candidates := CheckCandidates(a, cc)
	require.NotContains(t, candidates, "nullify", "nullify should be excluded for NOT NULL column")
	require.Contains(t, candidates, "free_text")
	require.Contains(t, candidates, "hash_hex")
}

func TestCheckCandidates_NullableJSONStartsWithMatchedThenEmptyJSONThenNullify(t *testing.T) {
	a := Assignment{
		Column:    ColumnInfo{Name: "data", Type: "jsonb", Nullable: true},
		Transform: "free_text", // matched transform
	}
	cc := ColumnInfo{Name: "data", Type: "jsonb", Nullable: true}

	candidates := CheckCandidates(a, cc)
	// Order: matched transform first, then empty_json, then nullify.
	require.Equal(t, []string{"free_text", "empty_json", "nullify"}, candidates)
}
