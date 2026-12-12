package secrets_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/secrets"
)

func lookupGenerated(t *testing.T, root, name string) string {
	t.Helper()
	src := secrets.NewDotEnvSource(secrets.GeneratedEnvPath(root))
	value, found, err := src.Lookup(t.Context(), name)
	require.NoError(t, err)
	require.True(t, found, "%s was written but the source cannot read it back", name)
	return value.Reveal()
}

func TestWriteGenerated_TwoNamesReadBackThroughTheDotEnvSource(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	require.NoError(t, secrets.WriteGenerated(root, "SESSION_SECRET", "first-value"))
	require.NoError(t, secrets.WriteGenerated(root, "WORKER_TOKEN", "second-value"))

	require.Equal(t, "first-value", lookupGenerated(t, root, "SESSION_SECRET"))
	require.Equal(t, "second-value", lookupGenerated(t, root, "WORKER_TOKEN"))
}

func TestWriteGenerated_TheFileAndItsDirectoryArePrivate(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Windows keeps privacy in the access control list, which privatefs tests on its own")
	}
	root := t.TempDir()
	require.NoError(t, secrets.WriteGenerated(root, "SESSION_SECRET", "a-value"))

	path := secrets.GeneratedEnvPath(root)
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	dir, err := os.Stat(filepath.Dir(path))
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o700), dir.Mode().Perm())
}

func TestWriteGenerated_ARepeatedNameIsRefusedAndNothingIsShown(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const kept = "kept-value-7f3a"
	const offered = "offered-value-9c1e"
	require.NoError(t, secrets.WriteGenerated(root, "SESSION_SECRET", kept))

	err := secrets.WriteGenerated(root, "SESSION_SECRET", offered)
	require.Error(t, err)
	require.Contains(t, err.Error(), "SESSION_SECRET", "the refusal names the variable")
	require.NotContains(t, err.Error(), kept, "the refusal must never show the stored value")
	require.NotContains(t, err.Error(), offered, "the refusal must never show the offered value")

	// A generated value is never replaced silently: the file still answers with the first one.
	require.Equal(t, kept, lookupGenerated(t, root, "SESSION_SECRET"))
}

func TestWriteGenerated_AnInvalidNameIsRefused(t *testing.T) {
	t.Parallel()
	cases := []string{"", "lower", "Mixed_Case", "1LEADING_DIGIT", "HAS-DASH", "HAS SPACE", "A=B"}
	for _, name := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			err := secrets.WriteGenerated(root, name, "some-value")
			require.Error(t, err)
			_, statErr := os.Stat(secrets.GeneratedEnvPath(root))
			require.True(t, os.IsNotExist(statErr), "a refused name must not create the file")
		})
	}
}

func TestWriteGenerated_AValueThatWouldNotReadBackIsRefused(t *testing.T) {
	t.Parallel()
	// Each of these would be altered or cut short by the dotenv reader, so the
	// application would receive something other than what was generated.
	cases := map[string]string{
		"empty":              "",
		"trailing space":     "value-with-space ",
		"leading space":      " value-with-space",
		"comment marker":     "value #tail",
		"quoted whole value": `"quoted"`,
		"line break":         "first\nsecond",
	}
	for label, value := range cases {
		t.Run(label, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			err := secrets.WriteGenerated(root, "SESSION_SECRET", value)
			require.Error(t, err)
			require.Contains(t, err.Error(), "SESSION_SECRET")
			if value != "" {
				require.NotContains(t, err.Error(), value, "the refusal must never show the value")
			}
		})
	}
}

func TestWriteGenerated_ConcurrentWritesOfDifferentNamesAllLand(t *testing.T) {
	t.Parallel()
	// Twenty writers read and rewrite the same file. The exclusive lock file
	// makes them take turns, so none reads a file another has not finished
	// writing. Without it each rename would drop the lines the others wrote.
	root := t.TempDir()
	const writers = 20
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for i := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- secrets.WriteGenerated(root, fmt.Sprintf("GENERATED_%02d", i), fmt.Sprintf("value-%02d", i))
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	names, err := secrets.GeneratedNames(root)
	require.NoError(t, err)
	require.Len(t, names, writers, "a write was lost")
	for i := range writers {
		require.Equal(t, fmt.Sprintf("value-%02d", i),
			lookupGenerated(t, root, fmt.Sprintf("GENERATED_%02d", i)))
	}
}

func TestGeneratedNames_ReturnsSortedNamesAndNeverAValue(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const secret = "never-returned-4d2b"
	require.NoError(t, secrets.WriteGenerated(root, "ZETA_TOKEN", secret))
	require.NoError(t, secrets.WriteGenerated(root, "ALPHA_SECRET", "other-value"))

	names, err := secrets.GeneratedNames(root)
	require.NoError(t, err)
	require.Equal(t, []string{"ALPHA_SECRET", "ZETA_TOKEN"}, names)
	for _, name := range names {
		require.NotContains(t, name, secret)
	}
}

func TestGeneratedNames_AMissingFileIsNilAndNotAnError(t *testing.T) {
	t.Parallel()
	names, err := secrets.GeneratedNames(t.TempDir())
	require.NoError(t, err)
	require.Nil(t, names)
}

func TestRandomSecret_IsSixtyFourHexCharactersAndDiffers(t *testing.T) {
	t.Parallel()
	hexOnly := regexp.MustCompile(`^[0-9a-f]{64}$`)

	first, err := secrets.RandomSecret()
	require.NoError(t, err)
	require.Regexp(t, hexOnly, first)

	second, err := secrets.RandomSecret()
	require.NoError(t, err)
	require.Regexp(t, hexOnly, second)
	require.NotEqual(t, first, second)
}

func TestWriteGenerated_IgnoresItsDirectoryBeforeWritingAValue(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Skipf("git is not available: %v %s", err, out)
	}
	require.NoError(t, secrets.WriteGenerated(root, "TOKEN_SEAL_KEY", strings.Repeat("a", 64)))

	status, err := exec.Command("git", "-C", root, "status", "--porcelain", "--untracked-files=all").CombinedOutput()
	require.NoError(t, err)
	require.Empty(t, strings.TrimSpace(string(status)), "nothing under .antifailure may show in git status")
	require.NoError(t, exec.Command("git", "-C", root, "check-ignore", "-q", ".antifailure/generated.env").Run())
}

func TestWriteGenerated_RefusesADirectoryThatDoesNotIgnoreItself(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := filepath.Join(root, ".antifailure")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("*.log\n"), 0o600))
	err := secrets.WriteGenerated(root, "WORKER_TOKEN", strings.Repeat("b", 64))
	require.Error(t, err)
	_, statErr := os.Stat(secrets.GeneratedEnvPath(root))
	require.True(t, os.IsNotExist(statErr), "no value is written when the directory is not ignored")
}
