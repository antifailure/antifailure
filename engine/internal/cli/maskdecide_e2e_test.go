package cli_test

// af mask decide, run the way a person runs it: through the command line, in a
// repository with a manifest, against the masking file the manifest names.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
)

const decideManifest = "version: 1\nname: shop\nservices:\n  - name: web\n    port: 3000\n"

func TestMaskDecide_RecordsReplacesRefusesAndPrintsTheHint(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeManifest(t, dir, decideManifest)
	masking := filepath.Join(dir, "masking.yaml")

	first := runCLI(t, dir, nil, "mask", "decide", "public.maker_accounts.id", "preserve",
		"--why", "A provider and a short id, kept as the account name.")
	require.Zero(t, first.code, first.stderr)
	require.Contains(t, first.stdout, "recorded: public.maker_accounts.id preserve")
	require.Contains(t, first.stdout, "Check it with: af mask plan")

	body, err := os.ReadFile(masking)
	require.NoError(t, err)
	require.Contains(t, string(body), `column: "id"`)

	second := runCLI(t, dir, nil, "mask", "decide", "public.maker_accounts.id", "hash_hex",
		"--why", "Grants access if it escapes.")
	require.Zero(t, second.code, second.stderr)
	require.Contains(t, second.stdout, "replaced the rule for public.maker_accounts.id hash_hex")

	after, err := os.ReadFile(masking)
	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(string(after), `column: "id"`), "the rule is replaced, not copied")
	require.Contains(t, string(after), "transform: hash_hex")

	noWhy := runCLI(t, dir, nil, "mask", "decide", "public.maker_accounts.id", "preserve")
	require.Equal(t, int(aferrors.ExitUsage), noWhy.code)
	require.Contains(t, noWhy.stderr, "say why: a decision is kept in the file so the next person can read it")

	badColumn := runCLI(t, dir, nil, "mask", "decide", "id", "preserve", "--why", "A reason.")
	require.Equal(t, int(aferrors.ExitUsage), badColumn.code)
	require.Contains(t, badColumn.stderr, "schema.table.column")

	unknown := runCLI(t, dir, nil, "mask", "decide", "public.t.c", "no_such_transform", "--why", "A reason.")
	require.NotZero(t, unknown.code)
	require.Contains(t, unknown.stderr, "does not exist")
}

func TestMaskDecide_JSONCarriesThePathAndTheReplacedFlag(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeManifest(t, dir, decideManifest)

	got := runCLI(t, dir, nil, "mask", "decide", "public.users.bio", "free_text",
		"--why", "Free text holds whatever somebody typed.", "-o", "json")
	require.Zero(t, got.code, got.stderr)
	var doc map[string]any
	require.NoError(t, json.Unmarshal([]byte(got.stdout), &doc))
	require.Equal(t, filepath.Join(dir, "masking.yaml"), doc["path"])
	require.Equal(t, "public.users", doc["table"])
	require.Equal(t, "bio", doc["column"])
	require.Equal(t, "free_text", doc["transform"])
	require.Equal(t, false, doc["replaced"])
}
