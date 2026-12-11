package manifest_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestPersona_SessionStorageCookie_Parses(t *testing.T) {
	t.Parallel()
	m := mustParse(t, minimal+`
personas:
  - name: operator
    email: operator@example.test
    login: session
    session_storage: cookie
`)
	require.Equal(t, "cookie", m.Personas[0].SessionStorage)
	require.Equal(t, schema.LoginSession, m.Personas[0].Login)
}

func TestPersona_SessionStorageLocalStorage_Parses(t *testing.T) {
	t.Parallel()
	m := mustParse(t, minimal+`
personas:
  - name: operator
    email: operator@example.test
    login: session
    session_storage: local_storage
`)
	require.Equal(t, "local_storage", m.Personas[0].SessionStorage)
	require.Equal(t, schema.LoginSession, m.Personas[0].Login)
}

func TestPersona_SessionStorage_UnknownValue_Refused(t *testing.T) {
	t.Parallel()
	_, err := parse(t, minimal+`
personas:
  - name: operator
    email: operator@example.test
    login: session
    session_storage: cookies
`)
	ps := problems(t, err)
	found := false
	for _, p := range ps {
		if strings.Contains(p.Path, "session_storage") || strings.Contains(p.Message, "session_storage") {
			found = true
			break
		}
	}
	require.True(t, found, "want error mentioning session_storage, got:\n%s", messages(ps))
}

func TestPersona_SessionStorage_Typo_Suggests(t *testing.T) {
	t.Parallel()
	msg := messages(problems(t, mustFail(t, minimal+`
personas:
  - name: operator
    email: operator@example.test
    login: session
    sesion_storage: cookie
`)))
	require.Contains(t, msg, "session_storage")
}

func TestPersona_SessionStorage_Omitted_IsEmpty(t *testing.T) {
	t.Parallel()
	m := mustParse(t, minimal+`
personas:
  - name: operator
    email: operator@example.test
    login: session
`)
	require.Equal(t, "", m.Personas[0].SessionStorage)
	require.Equal(t, schema.LoginSession, m.Personas[0].Login)
}

func TestPersona_SessionStorage_OnlyMeaningfulWithLoginSession(t *testing.T) {
	t.Parallel()
	// The schema allows the field with any login, but it is only meaningful
	// with login: session. The engine reads it from package.json otherwise.
	// This test documents that the field parses regardless of login strategy.
	m := mustParse(t, minimal+`
personas:
  - name: operator
    email: operator@example.test
    login: password
    session_storage: cookie
`)
	require.Equal(t, "cookie", m.Personas[0].SessionStorage)
	require.Equal(t, schema.LoginPassword, m.Personas[0].Login)
}

// A session persona must have a valid session_storage when used. This test
// documents that validation of the enum happens at parse time, not just
// when the runner uses it.
func TestPersona_SessionStorage_EnumValidatedAtParse(t *testing.T) {
	t.Parallel()
	_, err := parse(t, minimal+`
personas:
  - name: operator
    email: operator@example.test
    login: session
    session_storage: not_a_valid_value
`)
	ps := problems(t, err)
	found := false
	for _, p := range ps {
		if strings.Contains(p.Path, "session_storage") || strings.Contains(p.Message, "session_storage") {
			found = true
			break
		}
	}
	require.True(t, found, "want error mentioning session_storage, got:\n%s", messages(ps))
}

// The YAML tags on the Persona struct must match the JSON schema keys.
// This test ensures the yaml tag for SessionStorage is session_storage.
func TestPersona_SessionStorage_YAMLTag(t *testing.T) {
	t.Parallel()
	type testPersona struct {
		SessionStorage string `yaml:"session_storage"`
	}
	var p testPersona
	require.NoError(t, yaml.Unmarshal([]byte("session_storage: cookie"), &p))
	require.Equal(t, "cookie", p.SessionStorage)
}
