package detect_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/detect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestReleaseSettings(t *testing.T) {
	for _, key := range []string{"portal", "server"} {
		files := map[string]string{
			"Dockerfile":                 "FROM alpine\nCOPY . /app\nEXPOSE 8080\nCMD serve",
			".devcontainer/Dockerfile":   "FROM node\nCMD npm run dev",
			".devcontainer/compose.yaml": "services:\n  playground: {build: ., ports: [7777]}",
			"compose.yaml": `services:
  ` + key + `:
    image: org/portal:latest
    ports: ['80:8080']
    depends_on: [adapter]
    environment:
      - ROOT_URL=http://localhost
      - MONGO_URL=${CUSTOM_URL:-mongodb://adapter:27017/portal?directConnection=true}
      - PORT=8080
      - API_TOKEN=secret-canary
      - CACHE_URL=http://guest:private-canary@adapter:8000
      - EXTRA=${UNKNOWN}
  adapter:
    image: tools/adapter
    command: ['sh','-c','set -eu; run "$$MODE"']
    environment:
      MODE: ${MODE:-basic}
      RELEASE: latest/download
      CACHE_FILE: file:/data/store/
      DISABLED: false
      REMOTE_URL: https://real.invalid
      BUNDLED_URL: postgres://user:${PASSWORD:-private-canary}@db/db
  portal-dev:
    build: {context: ., dockerfile: .devcontainer/Dockerfile}
    ports: [8090]
`}
		res := run(t, "portal", files)
		requireDraftValidates(t, res.Draft, files)
		require.Len(t, res.Draft.Services, 2)
		site := res.Draft.Services[0]
		require.Equal(t, "Dockerfile", site.Build.Dockerfile)
		require.Equal(t, []string{"adapter"}, site.DependsOn)
		require.Contains(t, site.Env, schema.EnvVar{Name: "PORT", Value: "8080"})
		require.Contains(t, site.Env, schema.EnvVar{Name: "ROOT_URL", PublicURL: true})
		require.Contains(t, site.Env, schema.EnvVar{Name: "MONGO_URL", Value: "mongodb://adapter:27017/portal?directConnection=true"})
		helper := serviceNamed(t, res.Draft, "adapter")
		require.False(t, helper.Optional)
		require.Equal(t, []schema.EnvVar{{Name: "CACHE_FILE", Value: "file:/data/store/"}, {Name: "DISABLED", Value: "false"}, {Name: "MODE", Value: "basic"}, {Name: "RELEASE", Value: "latest/download"}}, helper.Env)
		data, err := json.Marshal(res)
		require.NoError(t, err)
		require.NotContains(t, string(data), "canary")
		require.NotContains(t, string(data), "real.invalid")
	}
}

func TestConflictingImageSettings(t *testing.T) {
	res := run(t, "portal", map[string]string{"Dockerfile": "FROM alpine\nEXPOSE 8080\nCMD serve", "compose.yaml": `services:
  portal:
    image: org/portal
    ports: [9876]
    depends_on: [queue]
    environment: [MODE=dev,ROOT_URL=http://localhost]
  queue: {image: tools/queue}
`})
	svc := res.Draft.Services[0]
	require.Equal(t, []schema.EnvVar{{Name: "MODE"}, {Name: "ROOT_URL"}}, svc.Env)
	require.Empty(t, svc.DependsOn)
	require.NotNil(t, imageQuestion(res))
	require.NotEmpty(t, res.Unapplied)
}

func TestPublicAddresses(t *testing.T) {
	for _, raw := range []string{"http://0.0.0.0:3000", "http://127.0.0.1:8080", "https://example.com", "https://tenant.example.com", "<url>", "changeme"} {
		files := map[string]string{"Dockerfile": "FROM alpine\nEXPOSE 8000\nCMD serve", ".env.example": "APP_URL=" + raw + "\nROOT_URL=https://example.com.other.org\nAPI_URL=http://localhost:1234\nSITE_URL=https://localhost.other.com\n"}
		require.Equal(t, []schema.EnvVar{{Name: "APP_URL", PublicURL: true}}, run(t, "portal", files).Draft.Services[0].Env, raw)
	}
}

func TestRealHostAndHelperDoNotInheritExample(t *testing.T) {
	files := map[string]string{
		"Dockerfile":   "FROM alpine\nEXPOSE 8000\nCMD serve",
		"compose.yaml": "services:\n  site: {build: ., environment: [ROOT_URL=https://shop.test]}\n  companion: {image: tools/service, ports: [8010]}",
		".env.example": "ROOT_URL=http://localhost\nAPP_URL=http://localhost\n",
	}
	res := run(t, "site", files)
	require.Equal(t, []schema.EnvVar{{Name: "APP_URL", PublicURL: true}}, res.Draft.Services[0].Env)
	require.Empty(t, serviceNamed(t, res.Draft, "companion").Env)
}

func TestEmptyComposeDefault(t *testing.T) {
	res := run(t, "site", map[string]string{"compose.yml": `services:
  site: {image: tools/server, ports: [8000]}
  helper:
    image: tools/helper
    environment:
      - OPTION=${APP_OPTION:-}
      - OTHER=
      - MISSING
      - CONFIG=${REQUIRED}
  second:
    image: tools/helper
    environment: {BLANK: "", PASSTHROUGH: null}
`})
	helper := serviceNamed(t, res.Draft, "helper")
	require.Len(t, helper.Env, 2)
	require.Equal(t, "OTHER", helper.Env[1].Name)
	require.True(t, helper.Env[1].HasValue())
	second := serviceNamed(t, res.Draft, "second")
	require.Len(t, second.Env, 1)
	require.Equal(t, "BLANK", second.Env[0].Name)
	require.True(t, second.Env[0].HasValue())
	require.Equal(t, "OPTION", helper.Env[0].Name)
	require.Empty(t, helper.Env[0].StoredName("helper"))
}

func TestFinalAddressRequiresService(t *testing.T) {
	for _, tc := range []struct {
		value    string
		optional bool
	}{
		{"mongodb://store:27017/data?directConnection=true", false},
		{"http://store:8080/", false}, {"redis://store:6379/0", false},
		{"http://store.other.test:8080", true}, {"https://other.test/store", true}, {"store", true},
	} {
		m := &schema.Manifest{Services: []schema.Service{
			{Name: "site", Kind: schema.ServiceWeb, Env: []schema.EnvVar{{Name: "TARGET_URL", Value: tc.value}}},
			{Name: "store", Kind: schema.ServiceWorker, Build: &schema.Build{Image: "test/store"}, DependsOn: []string{"index"}},
			{Name: "index", Kind: schema.ServiceWorker, Build: &schema.Build{Image: "test/index"}},
		}}
		res := detect.Result{Draft: m}
		res.MarkOptional()
		require.Equal(t, tc.optional, m.Services[1].Optional, tc.value)
		require.Equal(t, tc.optional, m.Services[2].Optional, tc.value)
	}
}

func TestSoftDependencyUsedByDefault(t *testing.T) {
	files := map[string]string{
		"Dockerfile": "FROM alpine\nCOPY . .\nEXPOSE 8080\nCMD serve",
		"compose.yaml": `services:
  portal:
    image: org/portal
    ports: [8080]
    environment: ['MONGO_URL=${DATABASE:-mongodb://store:27017/data?directConnection=true}']
    depends_on:
      store: {required: false}
      extra: {required: false}
      search: {condition: service_started}
  store: {image: tools/adapter, ports: [27017]}
  extra: {image: tools/extra}
  search: {image: tools/search}
`}
	res := run(t, "portal", files)
	require.False(t, serviceNamed(t, res.Draft, "store").Optional)
	require.False(t, serviceNamed(t, res.Draft, "search").Optional)
	require.True(t, serviceNamed(t, res.Draft, "extra").Optional)
	requireDraftValidates(t, res.Draft, files)
}

func TestSoftRedisWithAddress(t *testing.T) {
	files := map[string]string{
		"Dockerfile": "FROM alpine\nCOPY . .\nEXPOSE 8080\nCMD serve",
		"compose.yaml": `services:
  portal:
    build: .
    environment: ['REDIS_URL=${CACHE:-redis://cache:6379/0}']
    depends_on:
      cache: {required: false}
  cache: {image: redis:7}
`}
	res := run(t, "portal", files)
	require.False(t, serviceNamed(t, res.Draft, "cache").Optional)
	require.Equal(t, []string{"cache"}, res.Draft.Services[0].DependsOn)
	requireDraftValidates(t, res.Draft, files)
}
