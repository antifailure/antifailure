// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.

package cloudauth

// A credential endpoint that answers 200 and hands back no keys.
//
// Instance metadata does this. When the role in an instance profile cannot be
// assumed, because its trust policy no longer names EC2 or the role was
// deleted and recreated, the credentials document is still served with a 200.
// It carries a Code that is not Success and a Message, and no keys. Read as a
// success, that was a set of credentials with an empty key id and an empty
// secret, no expiry, and therefore held for the life of the process: every
// request was signed with nothing, AWS refused each one, and the refusal read
// as a wrong key on a machine where nobody had configured a key at all.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAWSChainRefusesAnInstanceRoleDocumentThatHoldsNoKeys(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/latest/api/token":
			_, _ = w.Write([]byte("a-session-token"))
		case r.URL.Path == "/latest/meta-data/iam/security-credentials/":
			_, _ = w.Write([]byte("proof-role\n"))
		case r.URL.Path == "/latest/meta-data/iam/security-credentials/proof-role":
			// What the metadata service serves for a role EC2 cannot assume.
			_, _ = w.Write([]byte(`{"Code":"AssumeRoleUnauthorizedAccess",` +
				`"Message":"EC2 cannot assume the role proof-role. Please see documentation at ` +
				`https://docs.aws.amazon.com/IAM/latest/UserGuide/troubleshoot_iam-ec2.html",` +
				`"LastUpdated":"2026-09-07T11:22:33Z"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	chain := NewAWSChain(func(string) string { return "" }, nil).WithMetadataBase(server.URL)
	got, err := chain.Credentials(t.Context())
	require.Error(t, err,
		"a credentials document with no keys in it was taken as credentials: %+v", got)
	require.ErrorIs(t, err, ErrNotConfigured)
	require.Contains(t, err.Error(), "proof-role")
	require.Contains(t, err.Error(), "AssumeRoleUnauthorizedAccess",
		"the one word the metadata service gave for why there are no keys was dropped")

	// And nothing was kept. The role is repaired from outside the instance,
	// and the next lookup has to ask again rather than sign with nothing.
	_, err = chain.Credentials(t.Context())
	require.Error(t, err, "the empty credentials were held and handed out on the second lookup")
}

func TestAWSChainRefusesAContainerEndpointDocumentThatHoldsNoKeys(t *testing.T) {
	// The same document from the other endpoint, with nothing in it to quote.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(server.Close)

	chain := NewAWSChain(func(name string) string {
		if name == "AWS_CONTAINER_CREDENTIALS_FULL_URI" {
			return server.URL + "/v1/credentials"
		}
		return ""
	}, nil)
	_, err := chain.Credentials(t.Context())
	require.Error(t, err)
	require.Contains(t, err.Error(), "the container credential endpoint")
	require.Contains(t, err.Error(), "no keys")
}

func TestAWSChainQuotesOnlyACodeShapedLikeOne(t *testing.T) {
	// The Code goes into an error that reaches a terminal or a log, so only
	// letters, digits, '_', '.' and '-' are passed on. Anything else is left
	// out and the rest of the message stays.
	for _, code := range []string{"\u001b[2J", "a\u00a0b", "Role\u202eName", "a\x00b", "vaults/prod/key"} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			body, _ := json.Marshal(map[string]string{"Code": code})
			_, _ = w.Write(body)
		}))
		chain := NewAWSChain(func(name string) string {
			if name == "AWS_CONTAINER_CREDENTIALS_FULL_URI" {
				return server.URL + "/v1/credentials"
			}
			return ""
		}, nil)
		_, err := chain.Credentials(t.Context())
		server.Close()
		require.Error(t, err)
		require.NotContains(t, err.Error(), code, "a Code not shaped like one was quoted: %q", code)
		require.Contains(t, err.Error(), "returned no keys, so")
	}
}
