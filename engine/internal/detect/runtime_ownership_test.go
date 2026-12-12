package detect_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// This is the Bonfire layout with no credentials or trading implementation.
func TestRuntimeOwnership_HelperImageIsNotAWebService(t *testing.T) {
	res := run(t, "research", map[string]string{
		"dashboard/package.json":           `{"name":"research-dashboard","dependencies":{"next":"15"},"scripts":{"start":"next start -p 3100"}}`,
		"dashboard/Dockerfile":             "FROM node:22\nEXPOSE 3100\nCMD [\"node\",\"server.js\"]\n",
		"engine/agents/sandbox/Dockerfile": "FROM python:3.12-slim\nWORKDIR /sandbox\nUSER nobody\n",
		"alembic.ini":                      "[alembic]\nscript_location = migrations\n",
	})
	require.Len(t, res.Draft.Services, 1)
}

func TestRuntimeOwnership_OrphanMigrationRequiresAnOwner(t *testing.T) {
	res := run(t, "research", map[string]string{
		"dashboard/package.json": `{"name":"dashboard","dependencies":{"next":"15"}}`,
		"alembic.ini":            "[alembic]\n",
	})
	var migration string
	for _, q := range res.Questions {
		if q.ID == "migration.research.service" {
			migration = q.Migration
		}
	}
	require.Equal(t, "alembic upgrade head", migration)
}

func TestRuntimeOwnership_OrphanMigrationIsNotAssignedBySortOrder(t *testing.T) {
	res := run(t, "research", map[string]string{
		"dashboard/package.json": `{"name":"dashboard","dependencies":{"next":"15"}}`,
		"alembic.ini":            "[alembic]\n",
	})
	require.Empty(t, serviceNamed(t, res.Draft, "dashboard").Migrate)
}

func TestRuntimeOwnership_ComposeCanSupplyTheImageCommand(t *testing.T) {
	res := run(t, "research", map[string]string{
		"compose.yaml":       "services:\n  api:\n    build: ./runtime\n    command: python app.py\n    ports:\n      - '8080:8080'\n",
		"runtime/Dockerfile": "FROM python:3.12-slim\nWORKDIR /app\n",
	})
	svc := serviceNamed(t, res.Draft, "api")
	var dockerfile string
	if svc.Build != nil {
		dockerfile = svc.Build.Dockerfile
	}
	require.Equal(t, "runtime/Dockerfile", dockerfile)
}

func TestRuntimeOwnership_UniqueLocalMigrationKeepsItsOwner(t *testing.T) {
	res := run(t, "research", map[string]string{
		"dashboard/package.json": `{"name":"ui","dependencies":{"next":"15"}}`,
		"dashboard/alembic.ini":  "[alembic]\n",
	})
	require.Equal(t, "alembic upgrade head", serviceNamed(t, res.Draft, "ui").Migrate)
}

func TestRuntimeOwnership_InheritedRuntimeIsReportedAsUnassigned(t *testing.T) {
	res := run(t, "research", map[string]string{
		"dashboard/package.json": `{"name":"dashboard","dependencies":{"next":"15"}}`,
		"proxy/Dockerfile":       "FROM nginx:stable\n",
	})
	require.Equal(t, []string{"proxy/Dockerfile"}, res.UnassignedImages)
}

func TestRuntimeOwnership_AssignedImageIsNotReportedMissing(t *testing.T) {
	res := run(t, "research", map[string]string{
		"compose.yaml":       "services:\n  api:\n    build: ./runtime\n    command: python app.py\n    ports:\n      - '8080:8080'\n",
		"runtime/Dockerfile": "FROM python:3.12-slim\nWORKDIR /app\n",
	})
	require.Empty(t, res.UnassignedImages)
}

// Two Vercel crons and one web service at the root, with supabase db push in
// the repository, used to ask which image runs the migration: the crons sat
// at the root too, so three candidates looked equally like an owner. A cron
// only calls a route on the web service, so the web service is the one owner
// and the question is not asked.
func TestRuntimeOwnership_VercelCronsDoNotCompeteForTheMigrationOwner(t *testing.T) {
	res := run(t, "shop", map[string]string{
		"package.json":         `{"name":"shop","dependencies":{"next":"16"},"scripts":{"start":"next start"}}`,
		"supabase/config.toml": "project_id = \"abc\"\n",
		"vercel.json": `{"crons":[` +
			`{"path":"/api/cron/publish","schedule":"0 * * * *"},` +
			`{"path":"/api/cron/metrics","schedule":"0 2 * * *"}]}`,
	})
	for _, q := range res.Questions {
		require.NotEqual(t, "migration.supabase.service", q.ID, "a cron is not an owner, so there is nothing to ask")
	}
	for _, s := range res.Draft.Services {
		if s.Kind == schema.ServiceCron {
			require.Empty(t, s.Migrate, "%s is a schedule and must not run a migration", s.Name)
		}
	}
}
