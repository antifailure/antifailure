package detect_test

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPackagingWorkflow(t *testing.T) {
	res := run(t, "shop", map[string]string{
		".dockerignore":               "*\n!app.py\n",
		"docker/default.Dockerfile":   "FROM python AS shop\nCOPY app.py .\nEXPOSE 9090\nCMD [\"python\",\"app.py\"]\nFROM shop AS extra\n",
		"docker-compose.yml":          "services:\n  shop:\n    image: company/shop:latest\n    ports:\n      - '9090:9090'\n",
		".github/workflows/build.yml": "jobs:\n  publish:\n    steps:\n      - uses: docker/build-push-action@v6\n        with:\n          context: .\n          file: ./docker/default.Dockerfile\n          target: shop\n          tags: company/shop:latest\n",
		"app.py":                      "print('ready')",
	})
	s := serviceNamed(t, res.Draft, "shop")
	require.NotNil(t, s.Build)
	require.Equal(t, "shop", s.Build.Target)
	require.Empty(t, s.Path)
}

func TestPackagingImagePort(t *testing.T) {
	res := run(t, "shop", map[string]string{
		"Docker/Dockerfile":  "FROM alpine\nCOPY ./Docker/site.conf /etc/\nENTRYPOINT [\"/start\"]\nEXPOSE 80\n",
		"Docker/site.conf":   "site",
		"Docker/compose.yml": "services:\n  shop:\n    image: company/shop:latest\n",
	})
	require.Len(t, res.Draft.Services, 1)
	s := serviceNamed(t, res.Draft, "shop")
	require.Equal(t, 80, s.Port)
	require.Equal(t, "Docker/Dockerfile", s.Build.Dockerfile)
}

func TestPackagingRelease(t *testing.T) {
	res := run(t, "shop", map[string]string{
		"docker/dockerfile":  "FROM node AS release\nCOPY package.json .\nEXPOSE 3001\nCMD [\"node\",\"server.js\"]\nFROM node AS upload-artifact\nRUN echo upload\n",
		"docker/compose.yml": "services:\n  shop:\n    image: company/shop:latest\n    ports:\n      - 3001:3001 # published\n",
		"package.json":       `{"name":"shop","dependencies":{"express":"5"},"scripts":{"start":"node app.js"}}`,
	})
	s := serviceNamed(t, res.Draft, "shop")
	require.NotNil(t, s.Build)
	require.Equal(t, "upload-artifact", s.Build.Target, "only an explicit publishing target can override the final stage")
	require.Equal(t, 3001, s.Port)
}

func TestPackagingVersion(t *testing.T) {
	res := run(t, "shop", map[string]string{
		"Makefile":          "release:\n\tdocker buildx build --build-arg GO_VERSION=$(shell cat GO_VERSION) -f docker/Dockerfile .\n",
		"GO_VERSION":        "1.23.3\n",
		"docker/Dockerfile": "ARG GO_VERSION=unset\nFROM golang:${GO_VERSION}\nCOPY . .\nEXPOSE 80\nCMD [\"serve\"]\n",
	})
	require.Equal(t, "1.23.3", res.Draft.Services[0].Build.Args["GO_VERSION"])
}

func TestPackagingExpose(t *testing.T) {
	res := run(t, "shop", map[string]string{"Dockerfile": "FROM alpine\nENV HTTP_PORT=8080\nEXPOSE ${HTTP_PORT}/tcp\nCMD [\"serve\"]\n"})
	require.Equal(t, 8080, res.Draft.Services[0].Port)
}

func TestPackagingSibling(t *testing.T) {
	res := run(t, "shop", map[string]string{
		"Docker/Dockerfile":        "FROM alpine\nCOPY ./Docker/site.conf /etc/\nENTRYPOINT [\"/start\"]\nEXPOSE 80\nCMD (test -f /conf) && serve\n",
		"Docker/site.conf":         "site",
		".devcontainer/Dockerfile": "FROM alpine\nEXPOSE 9000\nCMD [\"dev\"]\n",
		"Docker/demo/compose.yml":  "services:\n  shop:\n    image: company/shop:latest\n",
	})
	s := serviceNamed(t, res.Draft, "shop")
	require.NotNil(t, s.Build)
	require.Equal(t, "Docker/Dockerfile", s.Build.Dockerfile)
	require.Empty(t, s.Command)
}

func TestPackagingLocalAuth(t *testing.T) {
	res := run(t, "notes", map[string]string{
		"Dockerfile":                 "FROM python\nCMD [\"serve\"]\nEXPOSE 80\n",
		"server/auth/local/login.py": "import os\na=os.getenv('NOTES_USERNAME')\nb=os.getenv('NOTES_PASSWORD')\nc=os.getenv('NOTES_SECRET_KEY')",
	})
	require.Len(t, res.Draft.Services[0].Env, 3)
}
