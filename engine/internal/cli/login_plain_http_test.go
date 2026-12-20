package cli

import (
	"bytes"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/auth"
	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/redact"
)

// A control plane address that is plain HTTP on another machine, at the
// commands a person points at one.
//
// The refusal is the auth client's, and engine/internal/auth proves that no
// request leaves. What is proved here is what each command does with it: af
// login stops before a code is shown, af whoami says what to use instead, and
// af logout still removes the credential from this machine, because a sign in
// made before the refusal existed is stored under exactly such an address and
// has to be removable.
//
// The address is under .invalid, which never resolves, and none of these
// reaches the point of looking it up.
const plainHTTPPlane = "http://control-plane.invalid"

// runAgainstPlainHTTP runs one command with AF_CONTROL_PLANE_URL naming the
// plain HTTP address, and returns what it printed and the error.
func runAgainstPlainHTTP(t *testing.T, store *auth.Store, build func(*Env) *cobra.Command, args ...string) (string, error) {
	t.Helper()
	var buf bytes.Buffer
	e := &Env{
		Out:         NewOutput(&buf, &buf),
		Getenv:      func(k string) string { return map[string]string{"AF_CONTROL_PLANE_URL": plainHTTPPlane}[k] },
		Clock:       clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		Credentials: store,
		Redactor:    redact.New(),
	}
	cmd := build(e)
	// Never nil. A command given no arguments of its own reads the test
	// binary's, and the generator runs this package with a flag no command
	// here has.
	cmd.SetArgs(append([]string{}, args...))
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	err := cmd.Execute()
	return buf.String(), err
}

// storedInTheClear is a store holding a sign in made against the plain HTTP
// address, which is what af login left behind before it refused one.
func storedInTheClear(t *testing.T) *auth.Store {
	t.Helper()
	store := storeForTest(t)
	require.NoError(t, store.Save(auth.Credential{
		ControlPlane: auth.Normalise(plainHTTPPlane),
		Token:        "afu_stored_before_the_refusal",
		Login:        "newcomer",
		Organization: "newcomer",
	}))
	return store
}

func TestLogin_APlainHTTPControlPlaneIsRefusedBeforeACodeIsShown(t *testing.T) {
	store := storeForTest(t)

	out, err := runAgainstPlainHTTP(t, store, newLoginCommand, "--no-browser")

	require.Error(t, err)
	require.Contains(t, err.Error(), plainHTTPPlane+" is not https")
	require.Contains(t, err.Error(), "Use the https address of your control plane")
	require.NotContains(t, out, "Your code is", "a code was asked for over plain HTTP")

	_, loadErr := store.Load(auth.Normalise(plainHTTPPlane))
	require.ErrorIs(t, loadErr, auth.ErrNotSignedIn)
}

func TestWhoami_AStoredTokenIsNotPresentedToAPlainHTTPControlPlane(t *testing.T) {
	store := storedInTheClear(t)

	_, err := runAgainstPlainHTTP(t, store, newWhoamiCommand)

	require.Error(t, err)
	require.Contains(t, err.Error(), plainHTTPPlane+" is not https")
	require.NotContains(t, err.Error(), "afu_stored_before_the_refusal")
}

// The copy on this machine is still readable without asking anybody, so the
// refusal does not hide who the stored credential belongs to.
func TestWhoami_OfflineStillReadsACredentialStoredUnderAPlainHTTPAddress(t *testing.T) {
	store := storedInTheClear(t)

	out, err := runAgainstPlainHTTP(t, store, newWhoamiCommand, "--offline")

	require.NoError(t, err)
	require.Contains(t, out, "newcomer in newcomer")
}

// A logout whose revocation cannot be sent must still remove the local copy,
// and must say the token is live, or the credential stays on the laptop and
// nobody is told to revoke it in the console.
func TestLogout_ACredentialStoredUnderAPlainHTTPAddressIsStillRemoved(t *testing.T) {
	store := storedInTheClear(t)

	out, err := runAgainstPlainHTTP(t, store, newLogoutCommand)

	require.NoError(t, err)
	require.Contains(t, out, "Removed the credential for "+plainHTTPPlane)
	require.Contains(t, out, "the token was NOT revoked")
	require.Contains(t, out, plainHTTPPlane+" is not https")
	require.Contains(t, out, "Revoke it in the control plane under Command line")
	require.NotContains(t, out, "The token is revoked")
	require.NotContains(t, out, "afu_stored_before_the_refusal")

	_, loadErr := store.Load(auth.Normalise(plainHTTPPlane))
	require.ErrorIs(t, loadErr, auth.ErrNotSignedIn)
}
