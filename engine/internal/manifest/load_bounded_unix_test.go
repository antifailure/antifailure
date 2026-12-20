//go:build unix

package manifest_test

import (
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/manifest"
)

// The size limit was checked against what Stat reports and then the whole file
// was read, and those are different numbers for anything that is not a regular
// file. A pipe and a device both report zero, a manifest in a pull request can
// be a link to either, and a link to /dev/zero was read until the process ran
// out of memory.
//
// A pipe stands in for the device here, because what Load leaves in it says how
// much Load took. It offers a valid manifest followed by a comment twice the
// size of the limit, so a Load that stopped at the limit and parsed what it had
// would load a manifest it should have refused, and fails here as surely as one
// that read all of it.
func TestLoad_ReadsNoFurtherThanTheLimitWhateverTheFileClaimsToBe(t *testing.T) {
	t.Parallel()
	path, r, w := manifestPipe(t)

	offered := minimal + "#" + strings.Repeat("x", 2*manifest.MaxSize)
	wrote := make(chan error, 1)
	go func() {
		_, err := w.Write([]byte(offered))
		if closeErr := w.Close(); err == nil {
			err = closeErr
		}
		wrote <- err
	}()

	_, err := manifest.Load(path)
	// What Load did not read is still in the pipe, and the writer finishes once
	// it has been taken out.
	left, drainErr := io.ReadAll(r)
	require.NoError(t, drainErr)
	require.NoError(t, <-wrote)

	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFMAN005))
	require.Equal(t, manifest.MaxSize+1, len(offered)-len(left),
		"bytes Load read from a file whose limit is %d", manifest.MaxSize)
}

// The limit bounds the read; it does not refuse a path that is not a regular
// file. A process substitution passes a pipe as a path, and a manifest inside
// the limit that arrives through one is read to its end and loads as it always
// has.
func TestLoad_ReadsAManifestThatArrivesThroughAPipe(t *testing.T) {
	t.Parallel()
	path, _, w := manifestPipe(t)
	// Far smaller than what a pipe holds, so neither call waits for a reader.
	_, err := w.Write([]byte(minimal))
	require.NoError(t, err)
	require.NoError(t, w.Close())

	m, err := manifest.Load(path)
	require.NoError(t, err)
	require.Equal(t, "shop", m.Name)
}

// manifestPipe returns a pipe and the path of its reading end under /dev/fd,
// which is the path a shell's process substitution hands a command.
//
// It is an anonymous pipe and not a named one on purpose. In repeated runs on
// macOS, a named pipe opened from both ends at once now and then left the
// reader waiting in open after the writer had gone, or gave it an end of file
// before the writer had finished, and the test hung or failed with nothing
// wrong in Load.
func manifestPipe(t *testing.T) (path string, r, w *os.File) {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = r.Close()
		_ = w.Close()
	})
	return fmt.Sprintf("/dev/fd/%d", r.Fd()), r, w
}
