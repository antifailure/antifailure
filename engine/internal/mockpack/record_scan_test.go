package mockpack

import (
	"math/rand"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// referenceKeyValuePattern is the old regex credentialValues replaced. It is
// kept here only to prove the hand-written scan finds the same matches.
var referenceKeyValuePattern = regexp.MustCompile(`([A-Za-z][A-Za-z0-9_.-]{1,60})(["']?\s*[:=]\s*)(["']?)`)

// referenceCredentialValues is the old body of credentialValues, line for line,
// run against the old regex. It returns the same spans credentialValues
// returns: value start, then value end.
func referenceCredentialValues(in string) [][2]int {
	var spans [][2]int
	consumed := 0 // matches that start before this offset sit inside a value
	lineEnd := -1 // end of the line the last value ran to, when it is still valid
	for _, loc := range referenceKeyValuePattern.FindAllStringSubmatchIndex(in, -1) {
		if loc[0] < consumed {
			continue
		}
		if !isSecretName(normalizeName(in[loc[2]:loc[3]])) {
			continue
		}
		start := loc[7]
		if lineEnd < start {
			end := len(in)
			if i := strings.IndexAny(in[start:], "\r\n"); i >= 0 {
				end = start + i
			}
			lineEnd = end
		}
		spans = append(spans, [2]int{start, lineEnd})
		consumed = lineEnd
	}
	return spans
}

// checkCredentialSpans compares the old regex scan with the new scan on one
// input and fails when any span differs.
func checkCredentialSpans(t *testing.T, in string) {
	t.Helper()
	want := referenceCredentialValues(in)
	got, _ := credentialValues(in)
	if len(want) != len(got) {
		t.Fatalf("input %q: old regex found %d spans, new scan found %d: old=%v new=%v",
			in, len(want), len(got), want, got)
	}
	for i := range want {
		if want[i] != got[i] {
			t.Fatalf("input %q: span %d differs: old=%v new=%v: old=%v new=%v",
				in, i, want[i], got[i], want, got)
		}
	}
}

func TestCredentialValuesMatchesOldRegex(t *testing.T) {
	t.Parallel()
	inputs := []string{
		// empty and no match at all
		"",
		"nothing here",
		// only separators
		"=",
		":",
		"=:=:",
		":=",
		"=  =",
		"  \t \n  ",
		// names of 1 and 2 characters: one is too short, two is just enough
		"a=",
		"ab=",
		"ab",
		// names at and past the 61 character limit
		strings.Repeat("a", 60) + "=",
		strings.Repeat("a", 61) + "=",
		strings.Repeat("a", 62) + "=",
		strings.Repeat("a", 100) + "=",
		"a=" + strings.Repeat("b", 61),
		// quotes around names, separators and values
		`token="abc"`,
		`password='x'`,
		`"token"=x`,
		`token"=x`,
		`password : 'v'`,
		`token : "v"`,
		// spaces, tabs and newlines in and around separators
		"token=x",
		"token=x ",
		" token=x",
		"token = x",
		"token= x",
		"token= x ",
		"a=b\t:c=d",
		"token=x\nsecret=y\n",
		"token=x\r\nsecret=y",
		"key:.5",
		// chained pairs
		"token=x token=y",
		"a=a=a=",
		"a = b = c",
		// name characters: letters, digits, underscore, dot, hyphen
		"a.b=c",
		"a-b=c",
		"a_b=c",
		"a.b-c_d=e",
		"123=x",
		// unicode bytes are none of the pattern classes
		"ü=x",
		"token=ünicode",
	}
	for i, in := range inputs {
		in := in
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			t.Parallel()
			checkCredentialSpans(t, in)
		})
	}
}

func FuzzCredentialValues(f *testing.F) {
	seeds := []string{
		"", "=", ":", "a=", "ab=", "token=x", `token="x"`, `password : 'v'`,
		"a=a=a=", "token=x token=y", "token=x\nsecret=y\r\np=q",
		strings.Repeat("a", 60) + "=", strings.Repeat("a", 61) + "=",
		strings.Repeat("a", 62) + "=", strings.Repeat("a", 100) + "=", "ü=x",
	}
	for _, in := range seeds {
		f.Add(in)
	}
	f.Fuzz(func(t *testing.T, in string) {
		checkCredentialSpans(t, in)
	})
}

func TestCredentialValuesDeterministicLoop(t *testing.T) {
	// A fixed seed keeps the loop deterministic: 20000 inputs over the alphabet
	// ab_.-: =\t\n"'1Z, each up to 200 bytes, all checked against the old regex.
	const alphabet = "ab_.-: =\t\n\"'1Z"
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 20000; i++ {
		n := rng.Intn(201)
		b := make([]byte, n)
		for j := range b {
			b[j] = alphabet[rng.Intn(len(alphabet))]
		}
		checkCredentialSpans(t, string(b))
	}
}

// TestKeyValueMatchEqualsTheRegexOnEveryMatch compares every match, not only the
// ones with a credential name, so a name the scan gets wrong cannot hide behind
// the secret-name filter.
func TestKeyValueMatchEqualsTheRegexOnEveryMatch(t *testing.T) {
	const alphabet = "abZ09_.-: =\t\n\f\"'ü"
	rng := rand.New(rand.NewSource(7))
	check := func(in string) {
		t.Helper()
		var want [][3]int
		for _, loc := range referenceKeyValuePattern.FindAllStringSubmatchIndex(in, -1) {
			want = append(want, [3]int{loc[2], loc[3], loc[7]})
		}
		var got [][3]int
		pos := 0
		for {
			start, nameEnd, valueStart, _, ok := keyValueMatch(in, pos)
			if !ok {
				break
			}
			got = append(got, [3]int{start, nameEnd, valueStart})
			pos = valueStart
		}
		if len(want) != len(got) {
			t.Fatalf("input %q: regex %v, scan %v", in, want, got)
		}
		for i := range want {
			if want[i] != got[i] {
				t.Fatalf("input %q: match %d regex %v, scan %v", in, i, want, got)
			}
		}
	}
	for i := 0; i < 60000; i++ {
		b := make([]byte, rng.Intn(150))
		for j := range b {
			b[j] = alphabet[rng.Intn(len(alphabet))]
		}
		check(string(b))
	}
	for _, n := range []int{1, 2, 59, 60, 61, 62, 63, 130} {
		check(strings.Repeat("a", n) + "=")
		check(strings.Repeat("a", n) + `" = '`)
		check("=" + strings.Repeat("a", n) + ":" + strings.Repeat("b", n) + "=")
	}
}
