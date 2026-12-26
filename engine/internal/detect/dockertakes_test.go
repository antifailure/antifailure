package detect_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/detect"
)

func TestTakesCheckout(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		body, target string
		takes        bool
		base         string
	}{
		"only a base":                   {"FROM ghcr.io/acme/app:latest\n", "", false, "ghcr.io/acme/app:latest"},
		"a base and settings":           {"FROM acme/app\nENV A=1\nRUN apk add curl\nCMD [\"x\"]\n", "", false, "acme/app"},
		"a copy":                        {"FROM node\nCOPY . .\n", "", true, "node"},
		"an add":                        {"FROM node\nADD src /src\n", "", true, "node"},
		"a copy as a list":              {"FROM node\nCOPY [\"a b\", \"/x\"]\n", "", true, "node"},
		"an add of an address":          {"FROM node\nADD https://example.com/app.tar /app\n", "", false, "node"},
		"text in the file itself":       {"FROM node\nCOPY <<EOF /etc/x\nhello\nEOF\n", "", false, "node"},
		"a bind mount":                  {"FROM node\nRUN --mount=type=bind,target=/src make\n", "", true, "node"},
		"a bind mount by default":       {"FROM node\nRUN --mount=target=/src make\n", "", true, "node"},
		"a cache mount":                 {"FROM node\nRUN --mount=type=cache,target=/c make\n", "", false, "node"},
		"through a stage":               {"FROM go AS b\nCOPY . .\nFROM alpine\nCOPY --from=b /a /a\n", "", true, "alpine"},
		"through a stage's number":      {"FROM go\nCOPY . .\nFROM alpine\nCOPY --from=0 /a /a\n", "", true, "alpine"},
		"through a mounted stage":       {"FROM go AS b\nCOPY . .\nFROM alpine\nRUN --mount=type=bind,from=b,target=/b cp /b/a /a\n", "", true, "alpine"},
		"through a stage it starts on":  {"FROM go AS b\nCOPY . .\nFROM b\nRUN true\n", "", true, "go"},
		"a stage nothing uses":          {"FROM go AS b\nCOPY . .\nFROM acme/app\nCOPY --from=acme/tool /t /t\n", "", false, "acme/app"},
		"the target takes nothing":      {"FROM acme/app AS run\nRUN true\nFROM node AS dev\nCOPY . .\n", "run", false, "acme/app"},
		"the target takes the checkout": {"FROM node AS dev\nCOPY . .\nFROM acme/app AS run\n", "DEV", true, "node"},
		"a stage named like its base":   {"FROM node AS node\nRUN true\n", "", false, "node"},
		"a platform":                    {"FROM --platform=linux/arm64 acme/app\n", "", false, "acme/app"},
		"a base that copies by itself":  {"FROM node:24-onbuild\n", "", true, "node:24-onbuild"},
		"an argument's default":         {"ARG BASE=acme/app:1\nFROM ${BASE}\n", "", false, "acme/app:1"},
		"a quoted default":              {"ARG BASE=\"acme/app\"\nFROM $BASE\n", "", false, "acme/app"},
		"two arguments on a line":       {"ARG REG=ghcr.io TAG=2\nFROM ${REG}/acme/app:${TAG}\n", "", false, "ghcr.io/acme/app:2"},
		"an argument in another":        {"ARG REG=ghcr.io\nARG BASE=${REG}/acme/app\nFROM ${BASE}\n", "", false, "ghcr.io/acme/app"},
		"a default in the FROM":         {"ARG BASE\nFROM ${BASE:-acme/app}\n", "", false, "acme/app"},
		"the manifest's value":          {"ARG GIVEN=node\nFROM ${GIVEN}\n", "", false, "acme/given"},
		"the manifest's value alone":    {"ARG GIVEN\nFROM ${GIVEN}\n", "", false, "acme/given"},
		"a value nothing declares":      {"FROM ${UNKNOWN}\n", "", false, "${UNKNOWN}"},
		"an argument with no value":     {"ARG BASE\nFROM ${BASE}\n", "", false, "${BASE}"},
		"an argument given empty":       {"ARG EMPTY=node\nFROM ${EMPTY}\n", "", false, "${EMPTY}"},
		"an argument after a FROM":      {"FROM node AS a\nARG BASE=acme/app\nFROM ${BASE}\n", "", false, "${BASE}"},
		"a stage named by an argument":  {"ARG KIND=dev\nFROM node AS dev\nCOPY . .\nFROM ${KIND}\n", "", true, "node"},
		"not a Dockerfile":              {"hello\n", "", true, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			takes, base := detect.TakesCheckout(c.body, c.target, map[string]string{"GIVEN": "acme/given", "UNKNOWN": "acme/unknown", "EMPTY": ""})
			require.Equal(t, c.takes, takes)
			require.Equal(t, c.base, base)
		})
	}
}
