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
