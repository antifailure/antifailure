// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.

package cloudauth

// A token endpoint's refusal, in the shape a token endpoint gives one.
//
// The two error readers in this package were written against the documents the
// resource APIs return, where "error" is an object: Key Vault puts a code in
// it and Secret Manager a status. A token endpoint is OAuth 2.0, and RFC 6749
// section 5.2 makes "error" a string. Microsoft Entra and Google both follow
// it. Read as an object, the string does not decode, so every refused service
// principal and every refused service account was reported "with no error
// code", which is the one thing the refusal was passing through in order to
// tell a wrong secret from a wrong tenant.
//
// TestAzureReportsARefusalAsARejectedCredential could not see it, because its
// stand-in for Entra answers with the object shape Entra does not use. The
// bodies below are the ones the two services send.

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAzureNamesTheErrorEntraGaveForARefusedServicePrincipal(t *testing.T) {
	// The body Entra's v2.0 token endpoint returns for a wrong client secret.
	const refusal = `{"error":"invalid_client",` +
		`"error_description":"AADSTS7000215: Invalid client secret provided. Ensure the secret ` +
		`being sent in the request is the client secret value, not the client secret ID, for a ` +
		`secret added to app 'c'. Trace ID: 0f1e Correlation ID: 9a8b Timestamp: 2026-09-07 11:22:33Z",` +
		`"error_codes":[7000215],"timestamp":"2026-09-07 11:22:33Z","trace_id":"0f1e",` +
		`"correlation_id":"9a8b","error_uri":"https://login.microsoftonline.com/error?code=7000215"}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(refusal))
	}))
	t.Cleanup(server.Close)

	source := &AzureTokenSource{
		TenantID: "t", ClientID: "c", ClientSecret: "assembled-at-run-time",
		Authority: server.URL,
	}
	_, err := source.Token(t.Context())
	require.ErrorIs(t, err, ErrRejected)
	require.Contains(t, err.Error(), "invalid_client",
		"the refusal dropped the one word that tells a wrong secret from a wrong tenant")
	require.NotContains(t, err.Error(), "with no error code")
	// The code and never the description, which is unchanged.
	require.NotContains(t, err.Error(), "AADSTS7000215")
	require.NotContains(t, err.Error(), "assembled-at-run-time")
}

func TestGCPNamesTheErrorGoogleGaveForARefusedAssertion(t *testing.T) {
	// The body Google's token endpoint returns for a key that was deleted.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"Invalid JWT Signature."}`))
	}))
	t.Cleanup(server.Close)

	_, keyJSON := serviceAccountKey(t)
	account, err := ParseGCPServiceAccount(keyJSON)
	require.NoError(t, err)
	account.TokenURI = server.URL

	_, err = NewGCPTokenSource(account, "").Token(t.Context())
	require.ErrorIs(t, err, ErrRejected)
	require.Contains(t, err.Error(), "invalid_grant",
		"the refusal dropped the one word Google gave for why the assertion was refused")
	require.NotContains(t, err.Error(), "with no status")
	require.NotContains(t, err.Error(), "Invalid JWT Signature")
}

func TestTheResourceErrorShapesAreStillRead(t *testing.T) {
	// The control. The object shape is what Key Vault and Secret Manager send,
	// and both secret sources read their refusals through these.
	require.Equal(t, "SecretNotFound",
		AzureErrorCode([]byte(`{"error":{"code":"SecretNotFound","message":"A secret with (name/id) x was not found"}}`)))
	require.Equal(t, "PERMISSION_DENIED",
		GCPErrorStatus([]byte(`{"error":{"code":403,"message":"Permission denied on secret x","status":"PERMISSION_DENIED"}}`)))

	// And a body that is neither still says so rather than printing itself.
	require.Equal(t, "with no error code", AzureErrorCode([]byte(`<html>bad gateway</html>`)))
	require.Equal(t, "with no status", GCPErrorStatus([]byte(`{"error":""}`)))
	require.Equal(t, "with no error code", AzureErrorCode([]byte(`{"error":17}`)))
}

func TestAnErrorFieldIsReadWhateverItsCase(t *testing.T) {
	// encoding/json matches a struct field without regard to case, and the
	// readers before the token endpoint shape was added did.
	require.Equal(t, "Forbidden", AzureErrorCode([]byte(`{"error":{"Code":"Forbidden"}}`)))
	require.Equal(t, "PERMISSION_DENIED", GCPErrorStatus([]byte(`{"error":{"Status":"PERMISSION_DENIED"}}`)))
}

func TestOnlyACodeGivenAsAStringIsReported(t *testing.T) {
	// A string is reported only when it reads as a code, so a name, a path or
	// a control character in its place is left out of the message.
	for _, body := range []string{
		`{"error":"vaults/prod/secrets/payments-key"}`,
		`{"error":"\u001b[2J"}`,
		`{"error":"a\u00a0b"}`,
		`{"error":"not:a:code"}`,
	} {
		require.Equal(t, "with no error code", AzureErrorCode([]byte(body)), body)
		require.Equal(t, "with no status", GCPErrorStatus([]byte(body)), body)
	}
	require.Equal(t, "invalid_client", AzureErrorCode([]byte(`{"error":"invalid_client"}`)))
	require.Equal(t, "invalid_grant", GCPErrorStatus([]byte(`{"error":"invalid_grant"}`)))
}
