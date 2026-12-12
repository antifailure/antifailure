package recordpack

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/mockpack"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
)

// TestWrite_DeletesAPackThatHoldsAValueAfterItIsWritten plants a pack the
// sanitizer would never produce. The write must read it back, find the value,
// delete the file and name only the field path. It is not parallel, because it
// replaces a package variable.
func TestWrite_DeletesAPackThatHoldsAValueAfterItIsWritten(t *testing.T) {
	const sentinel = "SECRET-WRITE-FAKE-0026"
	saved := buildPack
	buildPack = func(host string, _ []mockpack.Recording) (mockpack.Pack, []string, error) {
		return mockpack.Pack{
			Name: "planted", Hosts: []string{host},
			Routes: []mockpack.Route{{
				Method: "GET", Path: "/v1/records", Status: 200, Literal: true,
				Body: json.RawMessage(`{"access_token":"` + sentinel + `"}`),
			}},
		}, nil, nil
	}
	t.Cleanup(func() { buildPack = saved })

	root := t.TempDir()
	const out = "fixtures/planted.json"
	res, err := Write(root, "api.example.test", []local.Recording{{
		Event: "recording", Host: "api.example.test", Method: "GET", Path: "/v1/records",
		Status: 200, ContentType: "application/json", Body: `{"ok":true}`,
	}}, Options{Out: out})
	require.Error(t, err)
	require.NotContains(t, err.Error(), sentinel)
	require.Contains(t, err.Error(), "/routes/0/body/access_token")
	require.False(t, res.Written)

	_, statErr := os.Stat(filepath.Join(root, filepath.FromSlash(out)))
	require.True(t, os.IsNotExist(statErr), "the pack that held a value was not deleted")
}
