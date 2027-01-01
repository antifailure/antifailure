package manifest_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/manifest"
)

func TestFirstBootSettings(t *testing.T) {
	const base = "version: 1\nname: portal\ndatabase: {provider: docker}\nservices:\n  - name: site\n"
	const web = "    port: 8000\n"
	const url = "    env: [{name: ROOT_URL, public_url: true"
	m := mustParse(t, base+web+"    create_if_empty: make create-tables\n    migrate: make migrate\n"+url+"}]\n")
	require.NotContains(t, manifest.SecretEnvNames(m), "ROOT_URL")
	explanation := manifest.Explain(m, 120)
	require.Contains(t, explanation, "this service's public URL")
	require.Contains(t, explanation, "make create-tables")
	for _, bad := range []string{web + "    create_if_empty: make init\n", "    kind: worker\n" + url + "}]\n", web + url + ", value: ''}]", web + url + ", from: OTHER}]", web + url + ", sandbox: true}]", web + url + ", scope: service}]"} {
		_, err := manifest.Parse([]byte(base+bad), "manifest", "")
		require.Error(t, err, bad)
	}
}

func TestAnOlderDraftRequiresItsStore(t *testing.T) {
	for _, tc := range []struct {
		address  string
		optional bool
	}{{"mongodb://helper:27017/data", false}, {"http://helper.invalid", true}} {
		m := mustParse(t, twoServices+"      - name: MONGO_URL\n        value: "+tc.address+"\n  - name: helper\n    kind: worker\n    command: run\n    optional: true\n")
		require.Equal(t, tc.optional, m.Services[1].Optional)
	}
}
