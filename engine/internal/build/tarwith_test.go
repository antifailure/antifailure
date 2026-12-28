package build

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

// Adding a generated Dockerfile to a build context must not cost a second
// copy of the context.
//
// The archive is held complete in memory, and the files a build adds to it are
// a few hundred bytes. They were appended by writing the whole archive into a
// new buffer first, which then grew to take them, so a build with a generated
// Dockerfile held its context two or three times over, and did so again for
// every attempt the builder made. The context here is 32 MiB; what the append
// may allocate is a small fraction of that.
//
// Not parallel, so that nothing else in the package is allocating while the
// two readings are taken.
func TestTarWith_AddsFilesWithoutCopyingTheContext(t *testing.T) {
	const size = 32 << 20
	c := &Context{tarball: make([]byte, size)}
	extra := map[string]string{"Dockerfile.antifailure": "FROM scratch\n"}

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	r := c.tarWith(extra)
	runtime.ReadMemStats(&after)

	allocated := after.TotalAlloc - before.TotalAlloc
	require.Less(t, allocated, uint64(1<<20),
		"appending one small file to a %d byte context allocated %d bytes", size, allocated)

	// And nothing of the context was lost to the saving: everything but its
	// terminator is still there, followed by the added entry and a new one.
	n, err := io.Copy(io.Discard, r)
	require.NoError(t, err)
	require.Greater(t, n, int64(size-2*512))
}

// What the daemon receives is one well formed archive: every file of the
// context, then the added files in name order, then the end of archive marker
// once and at the end.
func TestTarWith_TheResultIsTheContextFollowedByTheAddedFiles(t *testing.T) {
	t.Parallel()
	c := contextFor(t, map[string]string{"app.txt": "from the repository\n", "lib/util.txt": "also\n"})
	original := entries(t, c.Tar())

	got := entries(t, c.tarWith(map[string]string{
		"b.generated": "second\n",
		"a.generated": "first\n",
	}))

	require.Equal(t, append(original,
		entry{"a.generated", "first\n"},
		entry{"b.generated", "second\n"},
	), got)

	// With nothing to add it is the stored archive, byte for byte.
	same, err := io.ReadAll(c.tarWith(nil))
	require.NoError(t, err)
	require.True(t, bytes.Equal(c.tarball, same))
}

type entry struct{ name, body string }

func entries(t *testing.T, r io.Reader) []entry {
	t.Helper()
	var out []entry
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		require.NoError(t, err)
		if h.Typeflag != tar.TypeReg {
			continue
		}
		body, err := io.ReadAll(tr)
		require.NoError(t, err)
		out = append(out, entry{h.Name, string(body)})
	}
}
