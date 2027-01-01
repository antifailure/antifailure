package detect_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/detect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestOpenCheckout(t *testing.T) {
	for _, key := range []string{"shop", "server"} {
		for _, source := range []string{"", "def factory():\n    app = FastAPI()", "api = FastAPI()", "api = FastAPI()\nother = FastAPI()"} {
			t.Run(key+source, func(t *testing.T) {
				files := map[string]string{
					"requirements.txt": "fastapi\nuvicorn\n",
					"main.py":          source,
					"compose.yaml":     "services:\n  assistant:\n    image: tools/helper\n    ports: [9000]\n  setup:\n    image: tools/helper\n    command: load-data\n  " + key + ":\n    image: team/shop\n",
				}
				res := run(t, "shop", files)
				require.Len(t, res.Draft.Services, 3)
				s := res.Draft.Services[0]
				require.Equal(t, key, res.Draft.OpenedService())
				require.Equal(t, key, res.Draft.Name)
				require.False(t, s.Optional)
				require.Equal(t, 8000, s.Port)
				require.True(t, serviceNamed(t, res.Draft, "assistant").Optional)
				require.Equal(t, schema.ServiceWorker, serviceNamed(t, res.Draft, "setup").Kind)
				if source == "api = FastAPI()" {
					require.Contains(t, s.Command, "uvicorn main:api ")
					requireDraftValidates(t, res.Draft, files)
				} else {
					require.Empty(t, s.Command)
					for _, q := range res.Questions {
						if q.ID == "service."+key+".command" {
							require.Empty(t, q.Default)
							return
						}
					}
					t.Fatal("the start command needs an answer")
				}
			})
		}
	}
}

func TestStartPort(t *testing.T) {
	for _, tc := range []struct {
		cmd  string
		port int
	}{
		{"uvicorn api:app --port 8100", 8100}, {"gunicorn -b :8101 api:app", 8101}, {"rails server -p 8102", 8102},
		{"serve --port=8103", 8103}, {"queue --port-file 8000", 0}, {"queue --port 65536", 0}, {"queue --report-port 8000", 0}, {"queue", 0},
		{"psql -p 5432", 0}, {"echo --port 8080", 0}, {"celery worker -p 4", 0},
	} {
		t.Run(tc.cmd, func(t *testing.T) {
			for _, fixture := range []map[string]string{
				{"compose.yaml": "services:\n  jobs:\n    image: team/jobs\n    command: " + tc.cmd + "\n"},
				{"Procfile": "jobs: " + tc.cmd + "\n"},
			} {
				s := serviceNamed(t, run(t, "shop", fixture).Draft, "jobs")
				require.Equal(t, tc.port, s.Port)
				require.Equal(t, tc.port > 0, s.Kind == schema.ServiceWeb)
			}
			if tc.port > 0 {
				s := run(t, "shop", map[string]string{"Dockerfile": "FROM alpine\nCMD " + tc.cmd + "\n"}).Draft.Services[0]
				require.Equal(t, tc.port, s.Port)
			}
		})
	}
}

func TestHelperCannotReplaceAWorker(t *testing.T) {
	res := run(t, "shop", map[string]string{"Procfile": "jobs: run-queue\n", "compose.yaml": "services:\n  preview: {image: tools/view, ports: [8080]}\n"})
	require.Equal(t, "shop", res.Draft.Name)
	require.False(t, serviceNamed(t, res.Draft, "jobs").Optional)
}

func TestDatabaseChoices(t *testing.T) {
	var stack strings.Builder
	stack.WriteString("services:\n  web:\n    build: .\n    environment:\n      DATABASE_URL: postgres://primary:5432/app\n")
	for i := range 10 {
		fmt.Fprintf(&stack, "      OPTION_%d: http://store%d:9000\n", i, i)
	}
	stack.WriteString("  primary: {image: postgres:17}\n")
	for i := range 10 {
		fmt.Fprintf(&stack, "  store%d: {image: mysql, profiles: [choice%d]}\n", i, i)
	}
	res := run(t, "web", map[string]string{"compose.yaml": stack.String(), "Dockerfile": "FROM alpine\nEXPOSE 8080\nCMD serve\n"})
	require.Len(t, res.LeftOut, 10)
	db := detect.OfKind(res.Findings, detect.KindDatabase)
	require.Len(t, db, 1)
	require.Equal(t, "postgres", db[0].Subject)
	require.Empty(t, res.Draft.Services[0].DependsOn)
}

func TestDraftDoesNotCopyExampleAddresses(t *testing.T) {
	res := run(t, "web", map[string]string{"compose.yaml": "services:\n  web:\n    build: .\n    environment: [ROOT_URL=https://tenant1.example.com, APP_URL=http://localhost, PUBLIC_URL=http://localhost]\n",
		".env.example": "NEXTAUTH_URL=http://localhost:3000\nBASE_URL=https://shop.example.org\nSITE_URL=https://host.invalid\n",
		"Dockerfile":   "FROM alpine\nEXPOSE 8080\nCMD serve\n"})
	// The draft must still contain no literal or secret lookup.
	require.Equal(t, []schema.EnvVar{
		{Name: "APP_URL", PublicURL: true}, {Name: "NEXTAUTH_URL", PublicURL: true},
		{Name: "PUBLIC_URL", PublicURL: true}, {Name: "ROOT_URL", PublicURL: true}, {Name: "SITE_URL", PublicURL: true},
	}, res.Draft.Services[0].Env)
	classes := map[string]string{}
	for _, d := range res.Env {
		classes[d.Name] = d.Class
	}
	for _, name := range []string{"ROOT_URL", "APP_URL", "NEXTAUTH_URL", "PUBLIC_URL", "SITE_URL"} {
		require.Equal(t, detect.EnvClassProvided, classes[name], name)
	}
	require.Equal(t, detect.EnvClassUnknown, classes["BASE_URL"])
}

func TestDraftCopiedGoProgram(t *testing.T) {
	files := map[string]string{
		"Dockerfile":            "FROM alpine\nCOPY portal /portal\nEXPOSE 8123\nENTRYPOINT [\"/portal\"]\n",
		"go.mod":                "module example.org/portal/v2\ngo 1.24\n",
		"main.go":               "package main\nimport \"embed\"\n//go:embed frontend/dist\nvar FS embed.FS\nfunc main(){}\n",
		"frontend/package.json": `{"scripts":{"build":"vite build"},"dependencies":{"vite":"5"}}`}
	res := run(t, "checkout", files)
	require.Empty(t, res.Unapplied)
	require.Len(t, res.Draft.Services, 1)
	require.Equal(t, "Dockerfile", res.Draft.Services[0].Build.Dockerfile)
	require.Empty(t, res.Draft.Services[0].Command)
	requireDraftValidates(t, res.Draft, files)
	files["cmd/other/main.go"] = "package main\nfunc main(){}"
	require.NotEmpty(t, run(t, "checkout", files).Unapplied)
}

func TestInactiveBuildStaysOut(t *testing.T) {
	for _, profile := range []string{"profiles: [lab]", ""} {
		files := map[string]string{
			"compose.yaml":      "services:\n  web: {build: ., ports: [8000]}\n  alternative:\n    build: ./option\n    " + profile + "\n",
			"Dockerfile":        "FROM alpine\nEXPOSE 8000\nCMD serve\n",
			"option/Dockerfile": "FROM alpine\nEXPOSE 4567\nCMD alternate\n",
		}
		res := run(t, "web", files)
		if profile == "" {
			require.Len(t, res.Draft.Services, 2)
		} else {
			require.Equal(t, []string{"web"}, names(res))
		}
	}
}

func TestProfileChoicesWithCustomImages(t *testing.T) {
	res := run(t, "web", map[string]string{"Dockerfile": "FROM alpine\nEXPOSE 8000\nCMD serve\n", "compose.yaml": `services:
  web:
    build: .
    environment: [DRIVER=local, ONE_URL=http://one:1234, TWO_URL=http://two:3456]
  one: {image: tools/store1, profiles: [one]}
  two: {image: tools/store2, profiles: [two]}
`})
	require.Equal(t, []string{"web"}, names(res))
}

func TestServerCommandOnWorker(t *testing.T) {
	for _, tc := range []struct {
		cmd  string
		port int
	}{
		{"uvicorn api:app --port 8100", 8100}, {"gunicorn -b :8123 api:app", 8123}, {"rails server -p 3100", 3100}, {"queue run", 0},
	} {
		m, _, _ := detect.Merge([]detect.Finding{
			{Kind: detect.KindService, Subject: "api", Value: "worker"},
			{Kind: detect.KindCommand, Subject: "api", Value: tc.cmd},
		}, "checkout")
		require.Len(t, m.Services, 1)
		require.Equal(t, tc.port, m.Services[0].Port)
		require.Equal(t, tc.port > 0, m.Services[0].Kind == schema.ServiceWeb)
	}
}

func TestPythonEntryMustBeInTheBuild(t *testing.T) {
	files := map[string]string{"requirements.txt": "fastapi\nuvicorn\n", "main.py": "app = FastAPI()\n", ".dockerignore": "main.py\n"}
	res := run(t, "shop", files)
	require.Empty(t, res.Draft.Services[0].Command)
	require.Empty(t, questionNamed(t, res, "service.shop.command").Default)
	delete(files, ".dockerignore")
	require.Contains(t, run(t, "shop", files).Draft.Services[0].Command, "uvicorn main:app ")
}
