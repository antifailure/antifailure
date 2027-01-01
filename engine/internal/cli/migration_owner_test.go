package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func unassignedImageFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range map[string]string{
		"package.json":     `{"name":"dashboard","dependencies":{"next":"15"}}`,
		"proxy/Dockerfile": "FROM nginx:stable\n",
	} {
		filename := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(filename), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filename, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestUnassignedImage_SummaryNamesExcludedImage(t *testing.T) {
	dir := unassignedImageFixture(t)
	got := runCLI(t, dir, nil, "init", "--non-interactive")
	if got.code != 0 {
		t.Fatal(got.stderr)
	}
	require.Contains(t, got.stdout, "proxy/Dockerfile")
}

func TestUnassignedImage_JSONNamesExcludedImage(t *testing.T) {
	dir := unassignedImageFixture(t)
	got := runCLI(t, dir, nil, "init", "--non-interactive", "--output", "json")
	if got.code != 0 {
		t.Fatal(got.stderr)
	}
	var report struct {
		UnassignedImages []string `json:"unassigned_images"`
	}
	if err := json.Unmarshal([]byte(got.stdout), &report); err != nil {
		t.Fatal(err)
	}
	require.Equal(t, []string{"proxy/Dockerfile"}, report.UnassignedImages)
}

func migrationOwnerFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "dashboard"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"dashboard/package.json": `{"name":"dashboard","dependencies":{"next":"15"}}`,
		"alembic.ini":            "[alembic]\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// The one question that still has no default, because a migration command
// found outside every service has no service it can be guessed onto. The
// refusal names the flag that answers it, and not the flag the run already
// passed: an error that instructs the reader to do the thing they just did is
// a dead end, and --non-interactive used to answer a question it could not
// default with "pass --non-interactive".
func TestMigrationOwner_UnattendedRunRefusesToGuess(t *testing.T) {
	dir := migrationOwnerFixture(t)
	got := runCLI(t, dir, nil, "init", "--non-interactive", "--answer", "migration."+filepath.Base(dir)+".service=")
	require.NotZero(t, got.code)
	require.Contains(t, got.stderr, "AF-DET-004")
	require.Contains(t, got.stderr, "--answer migration."+filepath.Base(dir)+".service=")
	require.NotContains(t, got.stderr, "Pass --non-interactive", "the run already passed it")
	require.NoFileExists(t, filepath.Join(dir, "antifailure.yaml"))
}

func TestMigrationOwner_AnswerReachesWrittenManifest(t *testing.T) {
	dir := migrationOwnerFixture(t)
	got := runCLI(t, dir, nil, "init", "--non-interactive", "--answer", "migration."+filepath.Base(dir)+".service=dashboard")
	if got.code != 0 {
		t.Fatal(got.stderr)
	}
	body, err := os.ReadFile(filepath.Join(dir, "antifailure.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	require.Contains(t, string(body), "migrate: alembic upgrade head")
}

func TestMigrationOwner_ManualChoiceDisclosesMissingSetup(t *testing.T) {
	dir := migrationOwnerFixture(t)
	got := runCLI(t, dir, nil, "init", "--non-interactive", "--answer", "migration."+filepath.Base(dir)+".service=manual:configure")
	if got.code != 0 {
		t.Fatal(got.stderr)
	}
	require.Contains(t, got.stdout, "Not configured: alembic upgrade head")
}

func TestMigrationOwner_UnknownOwnerIsRefused(t *testing.T) {
	dir := migrationOwnerFixture(t)
	got := runCLI(t, dir, nil, "init", "--non-interactive", "--answer", "migration."+filepath.Base(dir)+".service=absent")
	require.Contains(t, got.stderr, "AF-DET-006")
}

func TestMigrationOwner_ManualChoiceRemainsInTheManifest(t *testing.T) {
	dir := migrationOwnerFixture(t)
	got := runCLI(t, dir, nil, "init", "--non-interactive", "--answer", "migration."+filepath.Base(dir)+".service=manual:configure")
	if got.code != 0 {
		t.Fatal(got.stderr)
	}
	body, err := os.ReadFile(filepath.Join(dir, "antifailure.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	require.Contains(t, string(body), "# Not configured: alembic upgrade head")
}

// A Supabase repository with Vercel crons used to refuse an unattended init
// with AF-DET-004: the migration's owner was a question, and the two crons
// sat at the same directory as the web service, so they were offered as
// owners. The crons now drop out, the web service is the owner, and the run
// needs no answer.
func TestMigrationOwner_CronsDoNotBlockAnUnattendedInit(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"package.json":         `{"name":"shop","dependencies":{"next":"16"},"scripts":{"start":"next start","db:push":"supabase db push"}}`,
		"supabase/config.toml": "project_id = \"abc\"\n",
		"vercel.json": `{"crons":[{"path":"/api/cron/publish","schedule":"0 * * * *"},` +
			`{"path":"/api/cron/metrics","schedule":"0 2 * * *"}]}`,
	} {
		filename := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(filename), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filename, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got := runCLI(t, dir, nil, "init", "--non-interactive")
	if got.code != 0 {
		t.Fatal(got.stderr)
	}
	require.NotContains(t, got.stdout, "migration.supabase.service")
	body, err := os.ReadFile(filepath.Join(dir, "antifailure.yaml"))
	require.NoError(t, err)
	require.NotContains(t, string(body), "migrate: supabase db push", "the migrate command is dropped, not run")
	require.Contains(t, got.stdout+got.stderr, "No migrate command was written for shop", "the note says why")
}

// The Supabase rule above is for the Supabase CLI only. Any other migration
// found outside a service directory, with two services that could each run it,
// still has no owner and is still asked, and the crons are not offered.
func TestMigrationOwner_NonSupabaseMigrationStillAsks(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"package.json":         `{"name":"root","scripts":{"migrate":"prisma migrate deploy"}}`,
		"prisma/schema.prisma": "datasource db {\n  provider = \"postgresql\"\n}\n",
		"apps/a/package.json":  `{"name":"a","dependencies":{"next":"16"}}`,
		"apps/b/package.json":  `{"name":"b","dependencies":{"next":"16"}}`,
		"vercel.json":          `{"crons":[{"path":"/api/cron/publish","schedule":"0 * * * *"}]}`,
	} {
		filename := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(filename), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filename, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got := runCLI(t, dir, nil, "init", "--non-interactive", "--answer", "migration."+filepath.Base(dir)+".service=")
	require.NotZero(t, got.code)
	require.Contains(t, got.stderr, "AF-DET-004")
	require.NotContains(t, got.stderr, "publish", "the cron is not offered as an owner")
}
