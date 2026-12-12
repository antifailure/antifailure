package check

import (
	"context"
	"encoding/hex"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// recordingService is a ServiceExecer that keeps every argument it is given, so a
// test can see exactly what crossed into a container.
type recordingService struct {
	digest string
	argv   [][]string
	cwds   []string
}

func (s *recordingService) Exec(_ context.Context, _ string, argv []string, cwd string, _ time.Duration) (ExecResult, error) {
	s.argv = append(s.argv, append([]string(nil), argv...))
	s.cwds = append(s.cwds, cwd)
	return ExecResult{ExitCode: 0, ImageDigest: s.digest}, nil
}

func (s *recordingService) ImageDigest(_ context.Context, _ string) (string, error) {
	return s.digest, nil
}

// A service check runs in a container, and nothing the cache keeps may cross into
// it: not the cache directory, not the repository id, not the key that authenticates
// the entries (raw or hex, or a prefix of its hex), and not the key the check was
// computed under. The check gets its argv and its working directory and nothing else.
func TestCache_AServiceCheckNeverSeesTheKeyOrTheCacheDirectory(t *testing.T) {
	root, _, _ := cacheRepo(t)
	svc := &recordingService{digest: "sha256:" + strings.Repeat("c", 64)}
	r, _ := cacheRunner(t, root)
	r.Service = svc
	spec := Spec{
		Name: "svc", Command: "npm", Args: []string{"test", "--", "src"}, Cwd: "web",
		Service: "api", Timeout: time.Minute, Inputs: []string{"src/**/*.go"},
	}

	first := one(t, r, spec)
	require.Equal(t, VerdictPass, first.Verdict, first.Detail)
	require.NotEmpty(t, first.InputsKey, "precondition: the key was computed for this run")
	again := one(t, r, spec)
	require.True(t, again.Cached, "precondition: the second run is answered from the record")
	require.Len(t, svc.argv, 1, "only the run that reached the service was sent to it")

	machine, err := os.ReadFile(keyFilePath(t))
	require.NoError(t, err)
	forbidden := []string{
		r.CacheDir,
		r.RepoID,
		string(r.CacheKey),
		hex.EncodeToString(r.CacheKey),
		hex.EncodeToString(r.CacheKey)[:16],
		string(machine),
		hex.EncodeToString(machine),
		first.InputsKey,
	}
	for _, f := range forbidden {
		require.NotEmpty(t, f, "a forbidden value must not be empty, or every argument would match it")
	}

	for _, argv := range svc.argv {
		for _, a := range argv {
			for _, f := range forbidden {
				require.NotContains(t, a, f, "a container argument must not carry the cache state")
			}
		}
	}
	for _, cwd := range svc.cwds {
		for _, f := range forbidden {
			require.NotContains(t, cwd, f, "the working directory must not carry the cache state")
		}
	}
}
