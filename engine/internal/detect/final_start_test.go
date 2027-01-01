package detect_test

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestStartModule(t *testing.T) {
	res := run(t, "checkout", map[string]string{"go.mod": "module example.org/team/portal\ngo 1.23\n", "main.go": "package main\nfunc main(){}"})
	require.Equal(t, "./portal", res.Draft.Services[0].Command)
}

func TestStartIgnore(t *testing.T) {
	res := run(t, "checkout", map[string]string{
		".dockerignore":         "tools\nstandalone\n",
		"package.json":          `{"name":"web","scripts":{"start":"node app.js"},"dependencies":{"express":"5"}}`,
		"tools/package.json":    `{"name":"tools","scripts":{"start":"node app.js"},"dependencies":{"express":"5"}}`,
		"standalone/Dockerfile": "FROM alpine\nCOPY serve.sh /app\nEXPOSE 8000\nCMD [\"/app\"]\n",
		"standalone/serve.sh":   "echo ok",
	})
	require.Len(t, res.LeftOut, 1)
	require.Contains(t, res.LeftOut[0].Why, ".dockerignore")
	require.Equal(t, "tools", res.LeftOut[0].Dir)
	require.Equal(t, "standalone", serviceNamed(t, res.Draft, "standalone").Build.Context)
}

func TestReaderCurl(t *testing.T) {
	for _, flag := range []string{"-fsSu ", "-fsSu", "-fsSU "} {
		res := run(t, "shop", map[string]string{"compose.yaml": "services:\n  web:\n    build: .\n    ports: [\"8080:8080\"]\n    command: curl " + flag + "test:fictional-login https://example.test\n"})
		if len(res.Draft.Services) > 0 && (res.Draft.Services[0].Command != "" || len(res.Draft.Services[0].Args) != 0) {
			t.Error("credential command retained")
		}
	}
}

func TestReaderPHPWeb(t *testing.T) {
	res := run(t, "shop", map[string]string{"index.php": "<?php", "composer.json": "{}", "vendor/autoload.php": "<?php"})
	require.Equal(t, 80, serviceNamed(t, res.Draft, "shop").Port)
}

func TestReaderHeroku(t *testing.T) {
	res := run(t, "shop", map[string]string{"index.php": "<?php", "composer.json": "{}", "vendor/autoload.php": "<?php", "Procfile": "web: vendor/bin/heroku-php-apache2\n"})
	require.Equal(t, "apache2-foreground", res.Draft.Services[0].Command)
}

func TestReaderPlainHTTP(t *testing.T) {
	res := run(t, "shop", map[string]string{"Dockerfile": "FROM nginx\nEXPOSE 80 443\n"})
	require.Equal(t, 80, res.Draft.Services[0].Port)
}
