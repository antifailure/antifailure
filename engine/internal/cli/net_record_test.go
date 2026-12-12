package cli_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/cli"
)

// The command reads recordings from a running environment, which a unit test
// does not have. What it can prove here is the refusals that come before any
// environment is touched, and that the failure it does reach is a plain
// message rather than a crash.

func TestNetRecord_NeedsTheHostFlag(t *testing.T) {
	t.Parallel()
	dir := withManifest(t, chainManifest)
	r := runCLI(t, dir, nil, "net", "record")
	require.Equal(t, 2, r.code, "a missing flag is a usage mistake")
	require.Contains(t, r.stderr, "host")
}

func TestNetRecord_ReportsAMissingManifest(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	r := runCLI(t, dir, nil, "net", "record", "--host", "api.example.test")
	require.Equal(t, 3, r.code, r.stderr)
	require.Contains(t, r.stderr, "AF-MAN-001")
}

func TestNetRecord_FailsWithAMessageNotAStackWhenNothingWasRecorded(t *testing.T) {
	t.Parallel()
	dir := withManifest(t, chainManifest)
	r := runCLI(t, dir, nil, "net", "record", "--host", "api.example.com", "--dry-run")
	require.NotZero(t, r.code, "nothing recorded is not a success")
	require.NotContains(t, r.stderr, "goroutine", "the failure is a message, not a stack")
	require.NotContains(t, r.stdout, "Wrote", "nothing was written")
}

func TestNetExplain_SaysWhenTheDecidingRuleRecords(t *testing.T) {
	t.Parallel()
	dir := withManifest(t, `version: 1
name: recorddemo
services:
  - name: web
    kind: web
    command: node server.js
    port: 3000
database:
  provider: docker
  version: 17
egress:
  default: block
  rules:
    - host: api.example.test
      mode: allow
      record: true
    - host: plain.example.test
      mode: allow
`)
	text := runCLI(t, dir, nil, "net", "explain", "GET", "https://api.example.test/v1/x")
	require.Zero(t, text.code, text.stderr)
	require.Contains(t, text.stdout, "Recording")
	require.Contains(t, text.stdout, "af net record")

	plain := runCLI(t, dir, nil, "net", "explain", "GET", "https://plain.example.test/v1/x")
	require.Zero(t, plain.code, plain.stderr)
	require.NotContains(t, plain.stdout, "Recording")

	js := runCLI(t, dir, nil, "net", "explain", "GET", "https://api.example.test/v1/x", "-o", "json")
	require.Zero(t, js.code, js.stderr)
	var doc cli.ExplainJSON
	require.NoError(t, json.Unmarshal([]byte(js.stdout), &doc))
	require.True(t, doc.Record)
}
