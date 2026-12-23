package mockpack_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/mockpack"
	"github.com/antifailure/antifailure/engine/internal/signin"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The way it travels: the engine writes the pack, and the sidecar reads it.
func TestASignInPackIsAskedFirstAndLeavesTheRest(t *testing.T) {
	people := signin.For(&schema.Manifest{Personas: []schema.Persona{{Name: "owner", Email: "owner@example.test", Login: schema.LoginGitHub}}})
	raw, err := json.Marshal(mockpack.Pack{Name: signin.PackName, Hosts: people.Hosts(), SignIn: people})
	require.NoError(t, err)
	pack, err := mockpack.Parse(raw)
	require.NoError(t, err)
	github, err := mockpack.Parse([]byte(`{"name":"github","hosts":["api.github.com","github.com"],"routes":[
		{"method":"GET","path":"/user","body":{"login":"the-app-itself"}},{"path":"/login/oauth/authorize","body":{}}]}`))
	require.NoError(t, err)
	e := mockpack.New([]mockpack.Pack{pack, github})

	page, ok := e.AnswerRequest(mockpack.Request{Host: "github.com", Method: "GET", Path: "/login/oauth/authorize",
		Query: url.Values{"client_id": {"x"}, "redirect_uri": {"http://127.0.0.1:3000/cb"}}})
	require.True(t, ok)
	require.Equal(t, signin.PackName, page.Pack)
	require.Equal(t, "github authorize", page.Route)
	require.Contains(t, string(page.Body), "Sign in as owner")

	own, ok := e.AnswerRequest(mockpack.Request{Host: "api.github.com", Method: "GET", Path: "/user", Header: http.Header{"Authorization": {"Bearer the-apps-own"}}})
	require.True(t, ok)
	require.Equal(t, "github", own.Pack)
	require.Contains(t, string(own.Body), "the-app-itself")
}
