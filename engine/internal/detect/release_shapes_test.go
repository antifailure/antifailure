package detect_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/detect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestWrappedGoProgram(t *testing.T) {
	const file = `FROM alpine AS fetcher
RUN apk add tini-static
FROM busybox
COPY --chown=user:user portal /bin/portal
COPY --chown=user:user docker/common/ /
COPY --chown=user:user docker/basic/ /
COPY --chown=user:user --from=fetcher /sbin/tini-static /bin/tini
EXPOSE 80
ENTRYPOINT ["tini","--","/init.sh"]
`
	files := map[string]string{
		"Dockerfile": file, "Dockerfile.alt": "FROM alpine\nCOPY portal /bin/portal\nEXPOSE 80",
		"compose.yaml":            "services:\n  portal: {image: owner/portal:latest, ports: ['8000:80']}",
		"go.mod":                  "module example.org/portal/v2\ngo 1.25.0\n",
		"main.go":                 "package main\nimport _ \"example.org/portal/v2/cmd\"\nfunc main(){}",
		"cmd/root.go":             "package cmd\nimport _ \"example.org/portal/v2/frontend\"",
		"frontend/assets.go":      "//go:build !dev\n\npackage frontend\nimport \"embed\"\n//go:embed dist/*\nvar assets embed.FS",
		"frontend/package.json":   `{"engines":{"node":">=24.0.0"},"scripts":{"build":"pnpm run typecheck && vite build"},"devDependencies":{"vite":"8"},"packageManager":"pnpm@10.33.4+sha512.123"}`,
		"frontend/pnpm-lock.yaml": "lockfileVersion: '9.0'", "docker/common/config": "ok",
		"docker/basic/init.sh": "#!/bin/sh\nexec portal \"$@\"\n", ".dockerignore": "frontend/dist\nfrontend/node_modules\n",
	}
	for _, tc := range []struct {
		name, replace, with string
		want                bool
	}{
		{"wrapper", "", "", true}, {"another command", "exec portal", "exec helper", false}, {"duplicate binary", "EXPOSE 80", "COPY portal /opt/portal\nEXPOSE 80", false}, {"stage collision", "fetcher", "af-go", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, body := range files {
				if tc.replace != "" {
					body = strings.ReplaceAll(body, tc.replace, tc.with)
				}
				p := filepath.Join(dir, name)
				require.NoError(t, os.MkdirAll(filepath.Dir(p), 0755))
				require.NoError(t, os.WriteFile(p, []byte(body), 0644))
			}
			res, err := detect.Run(t.Context(), os.DirFS(dir), "portal", detect.Options{})
			require.NoError(t, err)
			plan, _ := detect.GoProgramDockerfile(dir, res.Draft.Services[0], nil)
			if !tc.want {
				require.Empty(t, plan)
				return
			}
			require.Len(t, res.Draft.Services, 1)
			require.Contains(t, plan, "FROM node:24-")
			require.Contains(t, plan, "pnpm@10.33.4")
			require.Contains(t, plan, "pnpm install --frozen-lockfile")
			require.Contains(t, plan, "pnpm run build")
			require.Contains(t, plan, "FROM golang:1.25.0 AS af-go")
			require.Contains(t, plan, "/src/frontend/dist")
			require.Contains(t, plan, "go build -trimpath -o /out/portal .")
			require.Contains(t, plan, "COPY --from=af-go --chown=user:user /out/portal /bin/portal")
			require.Contains(t, plan, "COPY --chown=user:user --from=fetcher /sbin/tini-static /bin/tini")
			require.Contains(t, plan, `ENTRYPOINT ["tini","--","/init.sh"]`)
		})
	}
}

func TestWebpackListener(t *testing.T) {
	for _, tc := range []struct {
		cfg  string
		port int
	}{
		{"devServer: {client:{port: 88},port: 8123}", 8123},
		{"devServer: {port: process.env.PORT || 8124}", 5173},
		{"devServer: {port: 8123 + 1}", 5173},
		{"devServer: {client: {webSocketURL:{port: 9999}}}", 5173},
		{"/* devServer: {port: 9999} */", 5173},
	} {
		files := map[string]string{"package.json": `{"scripts":{"start":"webpack serve"},"devDependencies":{"vite":"8","webpack-dev-server":"5"}}`, "webpack.config.js": "module.exports={" + tc.cfg + "}"}
		require.Equal(t, tc.port, run(t, "portal", files).Draft.Services[0].Port, tc.cfg)
	}
}

func TestMakeWebpackServer(t *testing.T) {
	files := map[string]string{
		"package.json":      `{"scripts":{"start":"make dev"},"devDependencies":{"vite":"8","webpack-dev-server":"5.2.6"}}`,
		"Makefile":          "SERVER = ./node_modules/.bin/webpack serve --mode development --progress\ndev: css\n\t$(SERVER)\n",
		"webpack.config.js": `function getConfig(){return {host:'localhost',server: process.env.CLOUD ? 'http' : 'https'}} module.exports={devServer: prod ? {} : getConfig()}`,
	}
	s := run(t, "portal", files).Draft.Services[0]
	require.Equal(t, 8080, s.Port)
	require.Contains(t, s.Command, "npm run start")
	require.Contains(t, s.Command, "SERVER=")
	require.Contains(t, s.Command, "--host 0.0.0.0")
	require.Contains(t, s.Command, "--port $PORT")
	require.Contains(t, s.Command, "SERVER=CLOUD=1 ./node_modules/.bin/webpack serve")
	require.NotContains(t, s.Command, "--server-type")
	files["Makefile"] = "dev:\n\tother-command"
	require.Equal(t, "npm run start", run(t, "portal", files).Draft.Services[0].Command)
}

func TestNamedRelease(t *testing.T) {
	files := namedFixture()
	res := run(t, "meter", files)
	require.Len(t, res.Draft.Services, 1)
	s := res.Draft.Services[0]
	require.NotNil(t, s.Build)
	require.Equal(t, "docker-files/alpine.Dockerfile", s.Build.Dockerfile)
	require.Equal(t, "full", s.Build.Target)
	require.Empty(t, s.Command)
	require.Equal(t, 61208, s.Port)
	require.Contains(t, s.Env, schema.EnvVar{Name: "METER_OPT", Value: "-C /etc/meter/meter.conf -w --enable-plugin smart"})
	require.Contains(t, strings.Join(res.Unapplied, " "), "ubuntu.Dockerfile")
	requireDraftValidates(t, res.Draft, files)
	delete(files, ".github/workflows/publish.yml")
	q := questionNamed(t, run(t, "meter", files), "service.meter.dockerfile")
	require.Empty(t, q.Default)
	require.Contains(t, q.Prompt, "--answer service.meter.dockerfile=docker-files/ubuntu.Dockerfile")
}

func namedFixture() map[string]string {
	const recipe = `FROM OS AS base
FROM base AS release
COPY ./docker-compose/meter.conf /etc/meter/meter.conf
COPY ./meter/. /app/meter/
EXPOSE 61208
CMD ["/bin/sh","-c","python -m meter ${METER_OPT}"]
FROM release AS minimal
FROM release AS full
FROM full AS dev
`
	return map[string]string{
		"pyproject.toml":                 "[project]\nname='meter'\ndependencies=['fastapi']\n[project.scripts]\nmeter='meter:main'\n",
		"docker-files/alpine.Dockerfile": strings.Replace(recipe, "OS", "alpine", 1),
		"docker-files/ubuntu.Dockerfile": strings.Replace(recipe, "OS", "ubuntu", 1),
		"docker-compose/docker-compose.yml": `services:
  meter:
    image: owner/meter:latest-full
    healthcheck:
      test: ["CMD","curl","-f","http://localhost:61208/healthz"]
    volumes: ["./meter.conf:/meter/conf/meter.conf"]
    environment: ["METER_OPT=-C /meter/conf/meter.conf -w --enable-plugin smart"]
`,
		"docker-compose/meter.conf": "test", "meter/main.py": "# sample",
		"tests-data/tools/compose.yaml": "services:\n  other: {image: tools/helper, ports: [9999]}",
		".dockerignore":                 "*\n!meter/**/*.py\n!docker-compose/meter.conf\n!pyproject.toml\n",
		".github/workflows/publish.yml": `jobs:
  build:
    strategy:
      matrix:
        os: ['alpine','ubuntu']
    steps:
      - uses: docker/build-push-action@v6
        with:
          file: docker-files/${{ matrix.os }}.Dockerfile
          context: .
          target: ${{ matrix.tag.target }}
          tags: owner/meter:latest-full
`,
	}
}

func TestReleaseSelectionNeedsAgreement(t *testing.T) {
	files := namedFixture()
	files["docker-files/ubuntu.Dockerfile"] = strings.Replace(files["docker-files/ubuntu.Dockerfile"], "python -m meter", "python -m meter --alternate", 1)
	res := run(t, "meter", files)
	q := questionNamed(t, res, "service.meter.dockerfile")
	require.Empty(t, q.Default)
	require.Nil(t, res.Draft.Services[0].Build)
	require.False(t, q.ApplyDockerfile(res.Draft, "../outside.Dockerfile"))
	require.True(t, q.ApplyDockerfile(res.Draft, "docker-files/ubuntu.Dockerfile"))
	require.Equal(t, "full", res.Draft.Services[0].Build.Target)
	require.Contains(t, res.Draft.Services[0].Env, schema.EnvVar{Name: "METER_OPT", Value: "-C /etc/meter/meter.conf -w --enable-plugin smart"})
	files = namedFixture()
	files["docker-files/alpine.Dockerfile"] = strings.ReplaceAll(files["docker-files/alpine.Dockerfile"], "61208", "9999")
	res = run(t, "meter", files)
	require.Equal(t, "docker-files/ubuntu.Dockerfile", res.Draft.Services[0].Build.Dockerfile)
}

func TestDirectReleaseEntrypoint(t *testing.T) {
	files := map[string]string{
		"compose.yml":                "services:\n  meter: {image: org/meter:stable}\n",
		"packaging/linux.Dockerfile": "FROM alpine AS release\nWORKDIR /app\nCOPY . .\nEXPOSE 8765\nCMD [\"/app/meter\"]\nFROM release AS dev\nCMD debug",
		"meter":                      "test",
	}
	s := serviceNamed(t, run(t, "meter", files).Draft, "meter")
	require.NotNil(t, s.Build)
	require.Equal(t, "release", s.Build.Target)
	require.Equal(t, 8765, s.Port)
	files["compose.yml"] = "services:\n  meter: {image: other/server:stable}\n"
	require.Equal(t, schema.BuildImage, serviceNamed(t, run(t, "meter", files).Draft, "meter").Build.Strategy)
}
