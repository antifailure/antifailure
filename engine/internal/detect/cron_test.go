package detect_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/detect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

const nextApp = `{"name":"app","dependencies":{"next":"15.0.0"},"scripts":{"start":"next start"}}`

func crons(m *schema.Manifest) []schema.Service {
	var out []schema.Service
	for _, s := range m.Services {
		if s.Kind == schema.ServiceCron {
			out = append(out, s)
		}
	}
	return out
}

func notes(res *detect.Result, subject string) []detect.Finding {
	var out []detect.Finding
	for _, f := range detect.OfKind(res.Findings, detect.KindNote) {
		if f.Subject == subject {
			out = append(out, f)
		}
	}
	return out
}

func TestCron_VercelJSONCronsAreGETAndCallTheOnlyWebService(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"package.json": nextApp,
		"vercel.json":  `{"crons":[{"path":"/api/cron/tick","schedule":"* * * * *"}]}`,
	}
	res := run(t, "app", files)
	cs := crons(res.Draft)
	require.Len(t, cs, 1)
	require.True(t, cs[0].IsHTTPCron())
	require.Equal(t, "/api/cron/tick", cs[0].HealthPath)
	require.Empty(t, cs[0].Method, "GET is what a crons entry means, so nothing is written")
	require.Equal(t, "GET", cs[0].CronMethod())
	require.Equal(t, []string{"app"}, cs[0].DependsOn)
	requireDraftValidates(t, res.Draft, files)
}

func TestCron_SchedulesWithAPathKeepTheirMethod(t *testing.T) {
	t.Parallel()
	res := run(t, "app", map[string]string{
		"package.json": nextApp,
		"vercel.json": `{"schedules":{
			"nightly":{"schedule":"0 3 * * *","path":"/api/nightly","requestMethod":"GET"},
			"hourly":{"schedule":"0 * * * *","path":"/api/hourly"}}}`,
	})
	by := map[string]schema.Service{}
	for _, s := range crons(res.Draft) {
		by[s.HealthPath] = s
	}
	require.Len(t, by, 2)
	require.Empty(t, by["/api/nightly"].Method)
	require.Equal(t, "POST", by["/api/hourly"].Method, "a path schedule is POST unless it says otherwise")
}

func TestCron_PrivateTargetsAreNotesAndNotServices(t *testing.T) {
	t.Parallel()
	res := run(t, "app", map[string]string{
		"package.json": nextApp,
		"vercel.json": `{"schedules":{
			"cleanup":{"schedule":"0 * * * *","function":"api/cleanup"},
			"digest":{"schedule":"0 9 * * *","topic":"digests"}}}`,
	})
	require.Empty(t, crons(res.Draft))
	got := notes(res, "cron-private")
	require.Len(t, got, 2)
	require.Contains(t, got[0].Detail+got[1].Detail, "api/cleanup")
	require.Contains(t, got[0].Detail+got[1].Detail, "digests")
}

func TestCron_VercelTSIsReadWithoutRunningIt(t *testing.T) {
	t.Parallel()
	res := run(t, "app", map[string]string{
		"package.json": nextApp,
		"vercel.ts": "export const config = {\n  crons: [\n    { path: '/api/cron/scout', schedule: '17 * * * *' },\n" +
			"    { path: \"/api/cron/tick\", schedule: \"* * * * *\" },\n  ],\n};\n",
	})
	cs := crons(res.Draft)
	require.Len(t, cs, 2)
	paths := []string{cs[0].HealthPath, cs[1].HealthPath}
	require.ElementsMatch(t, []string{"/api/cron/scout", "/api/cron/tick"}, paths)
}

func TestCron_VercelTSSchedulesDefaultToPOST(t *testing.T) {
	t.Parallel()
	res := run(t, "app", map[string]string{
		"package.json": nextApp,
		"vercel.ts":    "export const config = { schedules: { sync: { schedule: '0 * * * *', path: '/api/sync' } } };\n",
	})
	cs := crons(res.Draft)
	require.Len(t, cs, 1)
	require.Equal(t, "POST", cs[0].Method)
}

func TestCron_AFileThatCannotBeReadIsANoteNotAGuess(t *testing.T) {
	t.Parallel()
	res := run(t, "app", map[string]string{
		"package.json": nextApp,
		"vercel.ts":    "import { routes } from './x';\nexport const config = { crons: routes.map(toCron) };\n",
	})
	require.Empty(t, crons(res.Draft))
	require.Len(t, notes(res, "cron-private"), 1)
}

func TestCron_TheSameRouteInTwoFilesIsOneService(t *testing.T) {
	t.Parallel()
	res := run(t, "app", map[string]string{
		"package.json": nextApp,
		"vercel.json":  `{"crons":[{"path":"/api/cron/tick","schedule":"* * * * *"}]}`,
		"vercel.ts":    "export const config = { crons: [{ path: '/api/cron/tick', schedule: '* * * * *' }] };\n",
	})
	require.Len(t, crons(res.Draft), 1)
}

func TestCron_SeveralWebServicesAskWhichOneIsCalled(t *testing.T) {
	t.Parallel()
	res := run(t, "mono", map[string]string{
		"package.json":          `{"name":"mono","private":true,"workspaces":["apps/*"]}`,
		"pnpm-workspace.yaml":   "packages:\n  - 'apps/*'\n",
		"apps/web/package.json": `{"name":"@mono/web","dependencies":{"next":"15.0.0"},"scripts":{"start":"next start"}}`,
		"apps/api/package.json": `{"name":"@mono/api","dependencies":{"fastify":"5.0.0"},"scripts":{"start":"node dist/index.js"}}`,
		"vercel.json":           `{"crons":[{"path":"/api/cron/tick","schedule":"* * * * *"}]}`,
	})
	cs := crons(res.Draft)
	require.Len(t, cs, 1)
	require.Empty(t, cs[0].DependsOn, "a guess would send the platform's secret to the wrong service")
	var asked *detect.Question
	for i := range res.Questions {
		if res.Questions[i].ID == "cron."+cs[0].Name+".target" {
			asked = &res.Questions[i]
		}
	}
	require.NotNil(t, asked)
	require.NotEmpty(t, asked.Default)
	require.GreaterOrEqual(t, len(asked.Options), 2)
}
