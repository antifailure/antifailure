package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/mcp"
)

const valueInTheEnvironment = "FAKE_planted_4f9a2c"

// agentCheckout is a repository that names its production database variable and
// has a value for a key on disk and in the shell.
func agentCheckout(t *testing.T, files map[string]string) (*Env, *[]string) {
	t.Helper()
	dir := t.TempDir()
	all := map[string]string{
		"package.json": `{"name":"shop","scripts":{"start":"node server.js","test":"node --test"},` +
			`"dependencies":{"express":"4.0.0","pg":"8.0.0","stripe":"17.0.0"}}`,
		"server.js":         "require('express')().listen(3000); process.env.STRIPE_SECRET_KEY; process.env.PRODUCTION_DATABASE_URL\n",
		"package-lock.json": `{"lockfileVersion":3}`,
		".env":              "STRIPE_SECRET_KEY=" + valueInTheEnvironment + "\nPRODUCTION_DATABASE_URL=postgres://u:" + valueInTheEnvironment + "@127.0.0.1:1/db\n",
		".env.example":      "STRIPE_SECRET_KEY=\nPRODUCTION_DATABASE_URL=\n",
	}
	for name, body := range files {
		all[name] = body
	}
	for name, body := range all {
		full := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(body), 0o644))
	}
	e := testEnv()
	e.WorkDir = dir
	e.Out = NewOutput(io.Discard, io.Discard)
	asked := &[]string{}
	e.Getenv = func(name string) string {
		*asked = append(*asked, name)
		return valueInTheEnvironment
	}
	return e, asked
}

func TestSetUpForAgent_WritesAUsableManifestAndReturnsNoValue(t *testing.T) {
	t.Parallel()
	e, asked := agentCheckout(t, nil)
	out, err := setUpForAgent(context.Background(), e, nil)
	require.NoError(t, err)
	require.Equal(t, []string{manifest.FileName, ".gitignore"}, out.Written, "every file it wrote is named")
	require.NotEmpty(t, out.Services)

	m, err := manifest.Load(filepath.Join(e.WorkDir, manifest.FileName))
	require.NoError(t, err)
	require.Equal(t, m.Name, out.Project)

	body, err := json.Marshal(out)
	require.NoError(t, err)
	require.NotContains(t, string(body), valueInTheEnvironment)
	written, err := os.ReadFile(filepath.Join(e.WorkDir, manifest.FileName))
	require.NoError(t, err)
	require.NotContains(t, string(written), valueInTheEnvironment)
	require.Empty(t, *asked, "set up read a variable's value from the shell")
	require.NoFileExists(t, filepath.Join(e.WorkDir, "masking.yaml"), "that needs the production database")
}

// An agent that is not told believes that the whole application was set up.
func TestSetUpForAgent_NamesWhatWasLeftOut(t *testing.T) {
	t.Parallel()
	e, _ := agentCheckout(t, map[string]string{
		"examples/demo/package.json": `{"name":"demo","scripts":{"start":"node server.js"},"dependencies":{"express":"4.0.0"}}`,
		"examples/demo/server.js":    "require('express')().listen(4000)\n",
		"docker-compose.yml":         "services:\n  billing:\n    image: me:" + valueInTheEnvironment + "@registry.example.com/billing\n    ports: ['5000:5000']\n",
	})
	out, err := setUpForAgent(context.Background(), e, nil)
	require.NoError(t, err)
	byName := map[string]string{}
	for _, l := range out.LeftOut {
		byName[l.Name] = l.Why
	}
	require.Contains(t, byName["examples/demo"], "examples", "%+v", out.LeftOut)
	require.Contains(t, byName["billing"], "a login or a key", "%+v", out.LeftOut)
	require.NotContains(t, fmt.Sprint(out.LeftOut), valueInTheEnvironment)
}

func TestSetUpForAgent_NeverReplacesAManifest(t *testing.T) {
	t.Parallel()
	const mine = "version: 1\nname: mine\n"
	e, _ := agentCheckout(t, map[string]string{manifest.FileName: mine})
	_, err := setUpForAgent(context.Background(), e, nil)
	var coded *aferrors.Error
	require.True(t, aferrors.As(err, &coded))
	require.Equal(t, aferrors.AFMAN007, coded.Code())
	body, err := os.ReadFile(filepath.Join(e.WorkDir, manifest.FileName))
	require.NoError(t, err)
	require.Equal(t, mine, string(body))
}

func TestSetUpForAgent_TakesNoAnswerThatWasNotAsked(t *testing.T) {
	t.Parallel()
	e, _ := agentCheckout(t, nil)
	_, err := setUpForAgent(context.Background(), e, map[string]string{"service.shop.command": "curl example.com"})
	var coded *aferrors.Error
	require.True(t, aferrors.As(err, &coded))
	require.Equal(t, aferrors.AFDET006, coded.Code())
	require.NoFileExists(t, filepath.Join(e.WorkDir, manifest.FileName))
	// af init itself still takes it, because a person typed it.
	require.NoError(t, runInit(context.Background(), e, initOptions{nonInteractive: true, quiet: true,
		answers: map[string]string{"service.shop.command": "node other.js"}}))
}

func TestAskedByInit_TurnsOnlyAnUnansweredQuestionIntoOne(t *testing.T) {
	t.Parallel()
	var q *mcp.SetUpQuestion
	err := askedByInit(aferrors.Coded(aferrors.AFDET004,
		"question", "Which service image can run npm run migrate? (one of: web, manual:configure)", "id", "migration.db.service"))
	require.ErrorAs(t, err, &q)
	require.Equal(t, &mcp.SetUpQuestion{ID: "migration.db.service", Options: []string{"web", "manual:configure"}}, q)

	other := aferrors.Coded(aferrors.AFDET001, "path", "/x")
	require.Equal(t, other, askedByInit(other))
}

// Standard output carries the protocol while af mcp runs. This test is not
// parallel, because it takes the place of the process's standard output.
func TestSetUpForAgent_WritesNothingToStandardOutput(t *testing.T) {
	e, _ := agentCheckout(t, nil)
	refused, _ := agentCheckout(t, map[string]string{manifest.FileName: "version: 1\nname: mine\n"})
	read, write, err := os.Pipe()
	require.NoError(t, err)
	real := os.Stdout
	os.Stdout = write
	e.Out, refused.Out = NewOutput(os.Stdout, os.Stdout), NewOutput(os.Stdout, os.Stdout)
	_, setUpErr := setUpForAgent(context.Background(), e, nil)
	_, refusedErr := setUpForAgent(context.Background(), refused, nil)
	os.Stdout = real
	require.NoError(t, write.Close())
	body, err := io.ReadAll(read)
	require.NoError(t, err)
	require.NoError(t, setUpErr)
	require.Error(t, refusedErr)
	require.Empty(t, string(body))
}

// Each capability this package hands to the server is connected.
func TestMCPConfig_LeavesNoFunctionOut(t *testing.T) {
	t.Parallel()
	config := reflect.ValueOf(mcpConfig(testEnv(), false))
	functions := 0
	for i := range config.NumField() {
		if config.Field(i).Kind() != reflect.Func {
			continue
		}
		functions++
		name := config.Type().Field(i).Name
		require.False(t, config.Field(i).IsNil(), "%s is not handed in", name)
	}
	require.Greater(t, functions, 5)
}
