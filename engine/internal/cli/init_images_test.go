package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The compose file a README hands to somebody who wants to use the project.
const releaseCompose = `services:
  web:
    image: ghcr.io/acme/shopfront:latest
    ports:
      - "3000:3000"
`

func TestInitPublishedImage_TheCheckoutIsBuiltAndTheReaderIsTold(t *testing.T) {
	t.Parallel()
	dir := imageSiblingRepo(t, releaseCompose)
	got := runCLI(t, dir, nil, "init", "--non-interactive")
	require.Equal(t, 0, got.code, got.stderr)
	require.Equal(t, []writtenService{theApplication}, writtenServices(t, dir))
	require.Contains(t, got.stdout, "service.shopfront.image", "the guess is listed under Assumed")
}

func TestInitPublishedImage_SomebodyCanSayTheImageIsNotTheirs(t *testing.T) {
	t.Parallel()
	dir := imageSiblingRepo(t, releaseCompose)
	got := runCLI(t, dir, nil, "init", "--non-interactive",
		"--answer", "service.shopfront.image=ghcr.io/acme/shopfront:latest")
	require.Equal(t, 0, got.code, got.stderr)
	require.Equal(t, []writtenService{{
		Name: "shopfront", Kind: schema.ServiceWeb, Port: 3000,
		Strategy: schema.BuildImage, Image: "ghcr.io/acme/shopfront:latest",
	}}, writtenServices(t, dir))
	body, err := os.ReadFile(filepath.Join(dir, "antifailure.yaml"))
	require.NoError(t, err)
	require.Contains(t, string(body), "external: true", "the answer is kept for the runs that come after")
	require.Contains(t, strings.Join(strings.Fields(got.stdout), " "),
		"runs the published image ghcr.io/acme/shopfront:latest. A change in this repository does not reach it.")
}

func TestInitPublishedImage_AnotherAnswerIsRefused(t *testing.T) {
	t.Parallel()
	dir := imageSiblingRepo(t, releaseCompose)
	got := runCLI(t, dir, nil, "init", "--non-interactive", "--answer", "service.shopfront.image=yes")
	require.NotEqual(t, 0, got.code)
	require.Contains(t, got.stderr, "checkout, ghcr.io/acme/shopfront:latest")
	require.NoFileExists(t, dir+"/antifailure.yaml")
}

func TestInitPublishedImage_AWithheldServiceIsInTheJSON(t *testing.T) {
	t.Parallel()
	dir := imageSiblingRepo(t, "services:\n  tool:\n    image: someone:hunter2@registry.example.com/tool:1\n    ports: [\"9000:9000\"]\n")
	got := runCLI(t, dir, nil, "init", "--non-interactive", "--output", "json")
	require.Zero(t, got.code, got.stderr)
	var report struct {
		Withheld []struct{ Service, File string }
	}
	require.NoError(t, json.Unmarshal([]byte(got.stdout), &report))
	require.Equal(t, []struct{ Service, File string }{{"tool", "docker-compose.yml"}}, report.Withheld)
	require.NotContains(t, got.stdout+got.stderr, "hunter2")
}
