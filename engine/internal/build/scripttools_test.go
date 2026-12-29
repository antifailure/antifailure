package build

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNodeScriptTools(t *testing.T) {
	for _, dir := range []string{"", "ui"} {
		for _, workspace := range []bool{true, false} {
			fs := mapFS{at(dir, "package.json"): `{"scripts":{"start":"make dev && bash boot.sh","prestart":"npm run fetch","fetch":"curl -f localhost","postinstall":"git status && node-gyp rebuild"}}`}
			if workspace {
				fs["package-lock.json"] = "{}"
			} else {
				fs[at(dir, "package-lock.json")] = "{}"
			}
			df := detect(t, fs, dir, "npm run start", 8080).Dockerfile
			before, _, ok := strings.Cut(df, "npm ci")
			require.True(t, ok)
			for _, tool := range []string{"git", "make", "python3", "g++"} {
				require.Contains(t, before, tool)
			}
			for _, tool := range []string{"make", "bash", "curl"} {
				require.Contains(t, df[strings.LastIndex(df, "FROM "):], tool)
			}
		}
	}
	plain := detect(t, mapFS{"package.json": `{"scripts":{"start":"node make.js","test":"make test","postinstall":"echo git"}}`}, "", "", 0)
	require.NotContains(t, plain.Dockerfile, "apt-get")
	require.Contains(t, plain.Dockerfile, "-slim")
}

func TestInstallExit127(t *testing.T) {
	msg := func(code string) string {
		err := buildFailure(errors.New("exit code: "+code), Request{Service: "api"}, "1s", "#4 0.2 npm error code "+code, "#4 0.3 npm error sh: 1: cmake: not found")
		return coded(t, err).Message()
	}
	require.Contains(t, msg("127"), "cmake")
	require.NotContains(t, msg("1"), "cmake")
}

func TestMakeOwnsSource(t *testing.T) {
	for _, dir := range []string{"", "ui"} {
		for _, hook := range []string{"", `,"postinstall":"patch-package"`} {
			fs := mapFS{at(dir, "package.json"): `{"scripts":{"start":"make dev"` + hook + `}}`, at(dir, "package-lock.json"): "{}"}
			df := detect(t, fs, dir, "npm run start", 8080).Dockerfile
			runtime := df[strings.LastIndex(df, "FROM "):]
			require.Contains(t, runtime, "--chown=node:node")
			if hook != "" {
				require.Contains(t, runtime, "COPY --from=deps --chown=node:node /app /app")
			} else {
				require.Contains(t, runtime, "COPY --chown=node:node . .")
			}
			require.Contains(t, runtime, "USER node")
			require.NotContains(t, runtime, "chmod 777")
		}
	}
	plain := detect(t, mapFS{"package.json": `{"scripts":{"start":"node app.js"}}`}, "", "", 8080)
	require.NotContains(t, plain.Dockerfile, "--chown=node:node")
}

func TestAbsentCopySource(t *testing.T) {
	for _, tc := range []struct {
		line string
		want bool
	}{
		{"COPY --chown=user:user portal /bin/portal", true},
		{"COPY --from=build /portal /bin/portal", false},
		{"COPY other /bin/portal", false},
	} {
		c := build(t, tree(t, map[string]string{"Dockerfile": "FROM alpine\n" + tc.line + "\n"}), "")
		e := coded(t, buildFailure(errors.New(`failed to compute cache key: "/portal": not found`), Request{Context: c, DockerfilePath: "Dockerfile", Service: "web"}, "2s"))
		require.Equal(t, tc.want, strings.Contains(e.Message(), "The Dockerfile copies `portal`, which is not in the repository. Something else has to build it first"))
		if tc.want {
			require.Contains(t, e.NextStep(), "af up")
		}
	}
}
