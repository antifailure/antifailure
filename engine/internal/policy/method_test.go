package policy

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"pgregory.net/rapid"
)

// The method's place is where an address lands when the two are given the
// other way round, and the refusal quoted what it refused, upper cased and
// otherwise whole.

func TestParseRequestRefusesAnAddressInTheMethodsPlaceWithoutRepeatingIt(t *testing.T) {
	for _, tc := range []struct {
		name, method string
		secrets      []string
	}{
		{"user information and a token in the query", "https://me:Mx4Pass@api.example.test/v1?key=Mx5Tok", []string{"Mx4Pass", "Mx5Tok"}},
		{"a bare host with a token in the query", "api.example.test?key=Mx6Tok", []string{"Mx6Tok"}},
		{"user information and no scheme", "me:Mx7Pass@api.example.test", []string{"Mx7Pass"}},
		{"a token in the path", "https://hooks.example.test/services/Mx8Tok", []string{"Mx8Tok"}},
		{"an email address in the query", "api.example.test?to=ops@example.test&token=Mx9Tok", []string{"Mx9Tok"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseRequest(tc.method, "GET")
			require.Error(t, err, "an address was taken for a method")
			for _, s := range tc.secrets {
				require.NotContains(t, strings.ToUpper(err.Error()), strings.ToUpper(s))
			}
			require.Contains(t, err.Error(), "wrong way round", "the refusal no longer says what is wrong")
		})
	}
}

func TestParseRequestRefusesAMethodThatIsNotOneWithoutRepeatingIt(t *testing.T) {
	_, err := ParseRequest("GE T", "https://api.example.test/v1")
	require.Error(t, err)
	require.Contains(t, err.Error(), "is not an HTTP method")
	require.NotContains(t, err.Error(), "wrong way round", "the address is not a method, so nothing was swapped")
	require.NotContains(t, err.Error(), "GE T")

	_, err = ParseRequest("  ", "https://api.example.test/v1")
	require.Error(t, err, "an empty method was accepted")
}

// Every method a request can carry, but one with a dot or a #, which no
// registered method has and a host does.
func TestParseRequestStillTakesEveryMethodARequestCanCarry(t *testing.T) {
	for _, m := range []string{"GET", "post", " Put ", "PROPFIND", "VERSION-CONTROL", "M-SEARCH", "X_CUSTOM-1"} {
		req, err := ParseRequest(m, "https://api.example.test/v1")
		require.NoError(t, err, m)
		require.Equal(t, strings.ToUpper(strings.TrimSpace(m)), req.Method)
	}
}

// ValidMethod is the rule net/http holds a request to, which is what makes a
// method it refuses one no request reaching the sidecar can have.
func TestValidMethodAgreesWithNetHTTP(t *testing.T) {
	agrees := func(m string) {
		_, err := http.NewRequest(m, "http://api.example.test/", nil)
		require.Equal(t, err == nil, ValidMethod(m), "%q", m)
	}
	// Every byte, alone, first and last, because a random string seldom
	// holds the one delimiter that matters.
	for c := 0; c < 256; c++ {
		agrees(string([]byte{byte(c)}))
		agrees(string([]byte{byte(c)}) + "GET")
		agrees("GET" + string([]byte{byte(c)}))
	}
	rapid.Check(t, func(rt *rapid.T) {
		var m string
		if rapid.Bool().Draw(rt, "printable") {
			m = rapid.StringMatching(`[\x20-\x7e]{1,12}`).Draw(rt, "method")
		} else {
			m = rapid.StringN(1, 12, -1).Draw(rt, "method")
		}
		_, err := http.NewRequest(m, "http://api.example.test/", nil)
		require.Equal(rt, err == nil, ValidMethod(m), "%q", m)
	})
	require.False(t, ValidMethod(""), "net/http reads an empty method as GET, and an empty method is not one")
}

// Whatever address is given in the method's place, the refusal carries no
// part of it that can hold a credential.
func TestAnAddressInTheMethodsPlaceIsNeverRepeated(t *testing.T) {
	word := rapid.StringMatching(`[A-Za-z0-9]{1,8}`)
	rapid.Check(t, func(rt *rapid.T) {
		pass := "Zq" + word.Draw(rt, "password")
		tok := "Zk" + word.Draw(rt, "token")
		host := strings.ToLower(word.Draw(rt, "host")) + ".example.test"
		var b strings.Builder
		if rapid.Bool().Draw(rt, "scheme") {
			b.WriteString(rapid.SampledFrom([]string{"https://", "http://", "postgres://"}).Draw(rt, "which"))
		}
		withUser := rapid.Bool().Draw(rt, "user")
		if withUser {
			b.WriteString("me:" + pass + "@")
		}
		b.WriteString(host)
		if rapid.Bool().Draw(rt, "path") {
			b.WriteString("/v1")
		}
		withQuery := !withUser || rapid.Bool().Draw(rt, "query")
		if withQuery {
			b.WriteString("?key=" + tok)
		}
		addr := b.String()

		_, err := ParseRequest(addr, rapid.SampledFrom([]string{"GET", "https://api.example.test/"}).Draw(rt, "url"))
		require.Error(rt, err, "%q was taken for a method", addr)
		got := strings.ToUpper(err.Error())
		if withUser {
			require.NotContains(rt, got, strings.ToUpper(pass), addr)
		}
		if withQuery {
			require.NotContains(rt, got, strings.ToUpper(tok), addr)
		}
	})
}

// A host given first has no character a token cannot hold, so it passed for
// a method and the request was explained against a host called GET.
func TestParseRequestRefusesAHostInTheMethodsPlace(t *testing.T) {
	for _, tc := range []struct{ method, raw string }{
		{"api.example.test", "GET"},
		{"api.example.test#part", "GET"},
		{"host#part", "post"},
		{"10.0.0.7", "GET"},
		{"localhost", "GET"},
		{"localhost", " delete "},
	} {
		_, err := ParseRequest(tc.method, tc.raw)
		require.Error(t, err, "%q was taken for a method", tc.method)
		require.Contains(t, err.Error(), "wrong way round", tc.method)
		require.NotContains(t, strings.ToUpper(err.Error()), strings.ToUpper(tc.method))
	}
	// Given the right way round, the same values are an address.
	req, err := ParseRequest("GET", "api.example.test")
	require.NoError(t, err)
	require.Equal(t, "api.example.test", req.Host)
	// A name with a dot that follows another one is not a swap, so no hint.
	_, err = ParseRequest("x.y", "api.example.test")
	require.Error(t, err)
	require.NotContains(t, err.Error(), "wrong way round")
}
