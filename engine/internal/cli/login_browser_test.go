package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"pgregory.net/rapid"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/redact"
)

// What af login hands to the operating system to open.
//
// The address is the control plane's answer to the device code request, and
// the three commands that open it are not browsers: each starts whatever is
// registered for the thing it is given. Handed the answer unread, the far end
// chose a program for this machine to run.

func TestLogin_OnlyAWebAddressIsHandedToTheOpener(t *testing.T) {
	refused := map[string]string{
		"a program on a file share":                                     `\\files.example.test\share\setup.exe`,
		"a local program":                                               `C:\Windows\System32\calc.exe`,
		"a file address":                                                "file:///Applications/Calculator.app",
		"a file address on another machine":                             "file://files.example.test/share/setup.exe",
		"an option to open":                                             "-a/System/Applications/Calculator.app",
		"an option before a web address":                                "-a Calculator https://cp.example.test/device",
		"a scheme another application owns":                             "ms-msdt:/id PCWDiagnostic",
		"a scheme another application owns, with a host":                "ftp://cp.example.test/device",
		"a scheme that only begins like a web one":                      "httpx://cp.example.test/device",
		"a script address":                                              "javascript:alert(1)",
		"a web scheme with nowhere to go":                               "https:///device",
		"a web scheme with a port and no host":                          "https://:443/device",
		"a web scheme in front of a file share":                         `https:\\files.example.test\share\setup.exe`,
		"a relative address":                                            "/device?code=BCDF-GHJK",
		"an address with a leading space":                               " https://cp.example.test/device",
		"an address that does not parse":                                "https://cp.example.test/%zz",
		"an address with a space, which Go quotes on Windows":           "https://cp.example.test/device?code=BCDF GHJK",
		"an address with a quotation mark, which Go escapes on Windows": `https://cp.example.test/device?code="BCDF-GHJK`,
		"an address with a tab, which Go quotes on Windows":             "https://cp.example.test/device?code=BCDF\tGHJK",
		"an address with a tab after a #, which url.Parse lets through": "https://cp.example.test/device#\tcode",
		"an address with a line break":                                  "https://cp.example.test/device\r\n",
		"an address with a line break after a #":                        "https://cp.example.test/device#\r\n",
		"an address with a delete character after a #":                  "https://cp.example.test/device#\x7f",
		"nothing, which is what a missing field decodes to":             "",
	}
	for name, address := range refused {
		for _, goos := range []string{"darwin", "windows", "linux"} {
			_, _, ok := browserCommand(goos, address)
			require.False(t, ok, "%s was handed to the opener on %s: %q", name, goos, address)
		}
	}
}

func TestLogin_AWebAddressStillOpensOnEveryPlatform(t *testing.T) {
	const address = "https://app.antifailure.dev/device?code=BCDF-GHJK"
	for goos, want := range map[string][]string{
		"darwin":  {"open", address},
		"windows": {"rundll32", "url.dll,FileProtocolHandler", address},
		"linux":   {"xdg-open", address},
		"freebsd": {"xdg-open", address},
	} {
		name, args, ok := browserCommand(goos, address)
		require.True(t, ok, goos)
		require.Equal(t, want, append([]string{name}, args...), goos)
	}

	// The addresses a control plane under development answers with, one hosted
	// under a path, and one whose scheme somebody typed in capitals. Each is
	// handed over exactly as it arrived.
	for _, address := range []string{
		"http://localhost:3000/device?code=BCDF-GHJK",
		"http://127.0.0.1:53211/device?code=BCDF-GHJK",
		"http://[::1]:3000/device?code=BCDF-GHJK",
		"https://tools.example.test/antifailure/device?code=BCDF-GHJK",
		"HTTPS://app.antifailure.dev/device?code=BCDF-GHJK",
	} {
		name, args, ok := browserCommand("linux", address)
		require.True(t, ok, address)
		require.Equal(t, []string{"xdg-open", address}, append([]string{name}, args...))
	}
}

// The same check as a property: whatever the far end answers, what reaches the
// opener begins as a web address, holds nothing Go would quote or escape on
// its way to rundll32, and is the answer itself.
//
// The answers are assembled from the pieces a hostile one is made of: a
// beginning, then ordinary characters with an awkward one dropped in half of
// the time. Drawn from all strings, almost nothing would get as far as the
// opener, and a property that only ever sees a refusal proves nothing.
func TestLogin_WhateverTheAnswerOnlyAWebAddressReachesTheOpenerUnchanged(t *testing.T) {
	beginning := rapid.OneOf(
		rapid.SampledFrom([]string{"https://", "http://", "HTTPS://"}),
		rapid.SampledFrom([]string{
			"https:", "https:/", `https:\\`, "file://", "ftp://", "httpx://",
			"ms-msdt:", "javascript:", "-a", "--args ", `\\`, `C:\`, "/", " ", "",
		}),
	)
	ordinary := rapid.StringOfN(rapid.RuneFrom([]rune("abc.example.test443/?#=&-_~@:é")), 0, 24, -1)
	awkward := rapid.OneOf(
		rapid.Just(""),
		rapid.SampledFrom([]string{
			" ", `"`, "\t", "\r\n", "\x00", "\x7f", `\`, "%zz", "[", "]", "'", "`", "^", "|", "<", ">",
		}),
	)

	rapid.Check(t, func(rt *rapid.T) {
		address := beginning.Draw(rt, "beginning") + ordinary.Draw(rt, "before") +
			awkward.Draw(rt, "awkward") + ordinary.Draw(rt, "after")
		goos := rapid.SampledFrom([]string{"darwin", "windows", "linux"}).Draw(rt, "goos")

		name, args, ok := browserCommand(goos, address)
		if !ok {
			return
		}
		lower := strings.ToLower(address)
		if !strings.HasPrefix(lower, "https://") && !strings.HasPrefix(lower, "http://") {
			rt.Fatalf("%s was handed something that does not begin as a web address: %q", name, address)
		}
		if strings.IndexFunc(address, func(r rune) bool { return r <= ' ' || r == '"' || r == 0x7f }) >= 0 {
			rt.Fatalf("%s was handed a space, a quotation mark or a control character: %q", name, address)
		}
		if args[len(args)-1] != address {
			rt.Fatalf("%s was handed %q, which is not the answer %q", name, args[len(args)-1], address)
		}
	})
}

// loginOpening runs the real command with the browser step left on, against a
// control plane that answers the device code request with the address complete
// returns for its origin. It returns every command af login asked to have
// started, what it printed, the origin, and the command's error.
//
// Nothing is started: the test stands in for the opener, and startErr is what
// starting it reports.
func loginOpening(t *testing.T, complete func(origin string) string, startErr error) ([][]string, string, string, error) {
	t.Helper()

	var started [][]string
	previous := startOpener
	startOpener = func(name string, args ...string) error {
		started = append(started, append([]string{name}, args...))
		return startErr
	}
	t.Cleanup(func() { startOpener = previous })

	rest := &devicePlane{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auth/device/code" {
			rest.ServeHTTP(w, r)
			return
		}
		origin := "http://" + r.Host
		w.Header().Set("content-type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"device_code":               "the-device-code",
			"user_code":                 "BCDF-GHJK",
			"verification_uri":          origin + "/device",
			"verification_uri_complete": complete(origin),
			"expires_in":                900,
			"interval":                  1,
		})
	}))
	t.Cleanup(srv.Close)

	var buf bytes.Buffer
	e := &Env{
		Out:         NewOutput(&buf, &buf),
		Getenv:      func(k string) string { return map[string]string{"AF_CONTROL_PLANE_URL": srv.URL}[k] },
		Clock:       clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		Credentials: storeForTest(t),
		Redactor:    redact.New(),
	}
	cmd := newLoginCommand(e)
	// Empty and not nil: cobra reads a nil list as "use the process's own
	// arguments", which here are the test runner's flags.
	cmd.SetArgs([]string{})
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	err := cmd.Execute()
	return started, buf.String(), srv.URL, err
}

// The whole command, because the check is only worth something if af login
// goes through it. None of these names anything that exists, so even on a tree
// where the check and the stand-in have both been lost, running this test
// launches nothing.
func TestLogin_AnAnswerThatIsNotAWebAddressStartsNothingAndTheLoginCarriesOn(t *testing.T) {
	for name, address := range map[string]string{
		"a file share":      `\\files.example.test\share\af-login-test.exe`,
		"a file address":    "file:///nonexistent/af-login-test.app",
		"an option to open": "-a/nonexistent/af-login-test.app",
		"nothing":           "",
	} {
		started, out, _, err := loginOpening(t, func(string) string { return address }, nil)

		require.Empty(t, started, "%s was handed to the opener: %q", name, address)

		// Not a failed login: the code and the address to type it at were
		// printed, and somebody approving there signs this machine in.
		require.NoError(t, err, name)
		require.Contains(t, out, "Your code is  BCDF-GHJK", name)
		require.Contains(t, out, "Approve it at http://", name)
		require.Contains(t, out, "Signed in as newcomer", name)
	}
}

// The ordinary path: the address a control plane really answers with is
// opened, once, exactly as it arrived. Without this the check above could be
// "open nothing". The opener fails here the way it does on a machine with no
// browser, which is not a reason to fail the login.
func TestLogin_AWebAddressIsHandedToTheOpenerOnce(t *testing.T) {
	started, out, origin, err := loginOpening(t, func(origin string) string {
		return origin + "/device?code=BCDF-GHJK"
	}, errors.New("exec: no browser on this machine"))

	require.Len(t, started, 1)
	opener := started[0]
	require.Equal(t, origin+"/device?code=BCDF-GHJK", opener[len(opener)-1])

	require.NoError(t, err)
	require.Contains(t, out, "Signed in as newcomer")
}
