package recordpack_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/recordpack"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
)

const host = "api.example.test"

func recording(method, path string, status int, body string) local.Recording {
	return local.Recording{
		Event: "recording", Host: host, Method: method, Path: path, Status: status,
		ContentType: "application/json", Body: body,
	}
}

func TestWrite_BuildsThePackAndKeepsTheRecordingsPrivate(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	res, err := recordpack.Write(root, host,
		[]local.Recording{recording("GET", "/v1/things", 200, `{"items":[]}`)},
		recordpack.Options{Out: "fixtures/api.example.test.json"})
	require.NoError(t, err)
	require.True(t, res.Written)
	require.Equal(t, 1, res.Received)
	require.Equal(t, 1, res.Kept)
	require.Equal(t, 1, res.Routes)

	packPath := filepath.Join(root, "fixtures", "api.example.test.json")
	pack, err := os.ReadFile(packPath)
	require.NoError(t, err)
	require.Contains(t, string(pack), `"/v1/things"`)

	recFile := filepath.Join(root, ".antifailure", "recordings", "api.example.test.jsonl")
	if runtime.GOOS != "windows" {
		info, err := os.Stat(recFile)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
		dirInfo, err := os.Stat(filepath.Dir(recFile))
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o700), dirInfo.Mode().Perm())
		packInfo, err := os.Stat(packPath)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o644), packInfo.Mode().Perm())
	}
}

func TestWrite_MergesKeepingTheEarlierResponseForEachShape(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	opts := recordpack.Options{Out: "fixtures/api.example.test.json"}

	_, err := recordpack.Write(root, host,
		[]local.Recording{recording("GET", "/v1/things", 200, `{"version":"first"}`)}, opts)
	require.NoError(t, err)

	res, err := recordpack.Write(root, host, []local.Recording{
		recording("GET", "/v1/things", 200, `{"version":"second"}`),
		recording("GET", "/v1/other", 200, `{"other":true}`),
	}, recordpack.Options{Out: opts.Out, Force: true})
	require.NoError(t, err)
	require.Equal(t, 2, res.Kept, "the repeated shape is not kept twice")
	require.Equal(t, 2, res.Routes)

	pack, err := os.ReadFile(filepath.Join(root, opts.Out))
	require.NoError(t, err)
	require.Contains(t, string(pack), "first", "a reviewed fixture is not changed by re-recording it")
	require.NotContains(t, string(pack), "second")
}

func TestWrite_IgnoresRecordingsForOtherHosts(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	other := recording("GET", "/v1/other", 200, `{}`)
	other.Host = "elsewhere.example.test"
	res, err := recordpack.Write(root, host,
		[]local.Recording{recording("GET", "/v1/things", 200, `{}`), other},
		recordpack.Options{Out: "fixtures/api.example.test.json"})
	require.NoError(t, err)
	require.Equal(t, 1, res.Received)
	require.Equal(t, 1, res.Routes)
}

func TestWrite_RefusesAnExistingPackUnlessForced(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	opts := recordpack.Options{Out: "fixtures/api.example.test.json"}
	require.NoError(t, os.MkdirAll(filepath.Join(root, "fixtures"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, opts.Out), []byte("hand written"), 0o644))

	recs := []local.Recording{recording("GET", "/v1/things", 200, `{}`)}
	_, err := recordpack.Write(root, host, recs, opts)
	require.ErrorContains(t, err, "already exists")
	kept, err := os.ReadFile(filepath.Join(root, opts.Out))
	require.NoError(t, err)
	require.Equal(t, "hand written", string(kept), "a refused write leaves the file alone")

	_, err = recordpack.Write(root, host, recs, recordpack.Options{Out: opts.Out, Force: true})
	require.NoError(t, err)
	replaced, err := os.ReadFile(filepath.Join(root, opts.Out))
	require.NoError(t, err)
	require.Contains(t, string(replaced), "/v1/things")
}

func TestWrite_DryRunBuildsAndWritesNothing(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	res, err := recordpack.Write(root, host,
		[]local.Recording{recording("GET", "/v1/things", 200, `{}`)},
		recordpack.Options{Out: "fixtures/api.example.test.json", DryRun: true})
	require.NoError(t, err)
	require.False(t, res.Written)
	require.Equal(t, 1, res.Routes)

	entries, err := os.ReadDir(root)
	require.NoError(t, err)
	require.Empty(t, entries, "a dry run leaves the repository exactly as it was, .antifailure included")
}

func TestWrite_RefusesAnOutputPathOutsideTheRepository(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	recs := []local.Recording{recording("GET", "/v1/things", 200, `{}`)}
	for _, out := range []string{"../escape.json", "fixtures/../../escape.json", "/etc/escape.json"} {
		_, err := recordpack.Write(root, host, recs, recordpack.Options{Out: out})
		require.Error(t, err, "output %q must be refused", out)
	}
	require.NoFileExists(t, filepath.Join(filepath.Dir(root), "escape.json"))
}

func TestWrite_RefusesAHostThatIsNotAFileNameSafeName(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for _, bad := range []string{"../evil", "a/b", "", ".hidden", "a..b"} {
		_, err := recordpack.Write(root, bad, nil, recordpack.Options{Out: "fixtures/x.json"})
		require.Error(t, err, "host %q must be refused", bad)
	}
}

func TestWrite_SaysWhenTheEnvironmentHeldNothingForTheHost(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	_, err := recordpack.Write(root, host, nil, recordpack.Options{Out: "fixtures/x.json"})
	require.ErrorIs(t, err, recordpack.ErrNoRecordings)
	require.NoDirExists(t, filepath.Join(root, "fixtures"))
}

func TestWrite_CarriesTheWarningsFromTheBuild(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	omitted := recording("GET", "/v1/files/logo", 200, "")
	omitted.ContentType = "image/png"
	omitted.BodyOmitted = true
	res, err := recordpack.Write(root, host,
		[]local.Recording{omitted}, recordpack.Options{Out: "fixtures/x.json", DryRun: true})
	require.NoError(t, err)
	require.Len(t, res.Warnings, 1)
	require.True(t, strings.Contains(res.Warnings[0], "image/png"))
}

func TestWrite_TheRecordingsFileHoldsOnlyWhatTheSidecarSanitized(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	_, err := recordpack.Write(root, host,
		[]local.Recording{recording("POST", "/v1/charges", 201, `{"id":"ch_1"}`)},
		recordpack.Options{Out: "fixtures/x.json"})
	require.NoError(t, err)

	body, err := os.ReadFile(filepath.Join(root, ".antifailure", "recordings", host+".jsonl"))
	require.NoError(t, err)
	var got local.Recording
	require.NoError(t, json.Unmarshal([]byte(strings.TrimSpace(string(body))), &got))
	require.Equal(t, "POST", got.Method)
	require.Equal(t, 201, got.Status)
	require.Equal(t, "recording", got.Event)
}

// The sidecar sanitizes before it writes, so a clean event is the normal case.
// The pack builder sanitizes again, so a line that somehow arrived unsanitized
// still cannot put a credential into a pack the repository commits.
func TestWrite_ThePackIsSanitizedEvenWhenAnEventArrivesUnsanitized(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	raw := recording("GET", "/v1/keys", 200, `{"access_token":"SECRET-FIELD-FAKE-0003","email":"real.person@example.org"}`)
	_, err := recordpack.Write(root, host, []local.Recording{raw},
		recordpack.Options{Out: "fixtures/api.example.test.json"})
	require.NoError(t, err)

	pack, err := os.ReadFile(filepath.Join(root, "fixtures", "api.example.test.json"))
	require.NoError(t, err)
	require.NotContains(t, string(pack), "SECRET-FIELD-FAKE-0003")
	require.NotContains(t, string(pack), "real.person@example.org")
	require.Contains(t, string(pack), "REDACTED")
}
