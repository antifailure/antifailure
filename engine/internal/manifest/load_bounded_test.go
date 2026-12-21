package manifest_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/manifest"
)

// A manifest of exactly the limit is read whole. Load reads through a bound of
// its own now, and a bound placed even one byte short would cut the end off a
// file the limit allows and parse what was left. The name is the file's last
// line, with no newline after it, so a shortened read is a different name or a
// missing one rather than a manifest that happens to load.
func TestLoad_ReadsAManifestOfExactlyTheLimitToItsEnd(t *testing.T) {
	t.Parallel()
	const head = "version: 1\nservices:\n  - name: web\n    port: 3000\n# "
	const tail = "\nname: shop"
	body := head + strings.Repeat("x", manifest.MaxSize-len(head)-len(tail)) + tail
	require.Len(t, body, manifest.MaxSize)
	path := filepath.Join(t.TempDir(), manifest.FileName)
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))

	m, err := manifest.Load(path)
	require.NoError(t, err)
	require.Equal(t, "shop", m.Name)
}
