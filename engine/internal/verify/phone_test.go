package verify_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Only the made up range is excused. A real number is found wherever it stands.
func TestPhone_ExcusesExactlyTheMadeUpRange(t *testing.T) {
	t.Parallel()
	d := detector(t, "phone")
	many := strings.Repeat("+10001234567, ", 30)
	for value, found := range map[string]bool{
		"+10001234567":                              false,
		"+10001234":                                 false,
		"+100012345678901":                          false,
		"call +10001234567 or +10007654321":         false,
		`{"name": "x", "phones": ["+10001234567"]}`: false,
		many: false,
		"tel +1 000 123 4567, phone (000) 123-4567":             false,
		"mobile +100 090 0766":                                  false,
		"mobile +100 190 0766":                                  true,
		"mobile +101 090 0766":                                  true,
		"mobile 100 090 0766":                                   true,
		"mobile +100 090 0766 or 415 555 0132":                  true,
		"phone +10001234567, 415 555 0132":                      true,
		"phone +1 000 123 4567 415 555 0132":                    true,
		"tel 415 555 0132 +10001234567":                         true,
		"mobile +353 123 4567":                                  true,
		"+10011234567":                                          true, // one digit outside
		"+10101234567":                                          true,
		"+11001234567":                                          true,
		"+20001234567":                                          true,
		"+14155550132":                                          true,
		"+447700900123":                                         true,
		"+99912345678":                                          true,
		"+10001234567 +14155550132":                             true,
		"+14155550132 +10001234567":                             true,
		"+10001234567+14155550132":                              true,
		many + "+14155550132":                                   true,
		"ring +10001234567, or his wife on +447700900123.":      true,
		`{"a": {"old": "+10001234567", "new": "+14155550132"}}`: true,
		"+10001234567 or phone 415 555 0132":                    true,
	} {
		require.Equal(t, found, d.Match(value), value)
	}
}
