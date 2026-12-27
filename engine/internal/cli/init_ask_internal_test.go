package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/detect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func askEnv(typed string) (*Env, *bytes.Buffer) {
	var out bytes.Buffer
	return &Env{Stdin: strings.NewReader(typed), Out: NewOutput(&out, &out)}, &out
}

func TestResolveQuestions_OnePossibleAnswerIsNotAsked(t *testing.T) {
	t.Parallel()
	env, out := askEnv("4000\n")
	res := &detect.Result{
		Draft: &schema.Manifest{Services: []schema.Service{{Name: "a"}, {Name: "b"}}},
		Questions: []detect.Question{
			{ID: "service.a.port", Prompt: "Which port does a listen on?", Options: []string{"8080"}, Default: "8080"},
			{ID: "service.b.port", Prompt: "Which port does b listen on?", Options: []string{"3000", "4000"}, Default: "3000"},
		},
	}
	assumed := map[string]string{}
	require.NoError(t, resolveQuestions(env, res, initOptions{}, assumed))
	require.NotContains(t, out.String(), "Which port does a listen on?")
	require.Contains(t, out.String(), "Which port does b listen on?")
	require.Equal(t, 8080, res.Draft.Services[0].Port)
	require.Equal(t, 4000, res.Draft.Services[1].Port)
	require.Equal(t, map[string]string{"service.a.port": "8080"}, assumed, "what was not asked is disclosed")
}

func TestAsk(t *testing.T) {
	t.Parallel()
	owner := detect.Question{ID: "migration.db.service", Options: []string{"api", "web", "manual:configure"}}
	port := detect.Question{ID: "service.a.port", Options: []string{"3000", "4000"}, Default: "3000"}
	command := detect.Question{ID: "service.a.command"}
	for name, c := range map[string]struct {
		q     detect.Question
		typed string
		want  string
	}{
		"by name":                                {owner, "web\n", "web"},
		"by number":                              {owner, "2\n", "web"},
		"return with no default is asked again":  {owner, "\n\napi\n", "api"},
		"a wrong answer is asked again":          {owner, "wbe\n9\nweb\n", "web"},
		"return takes the default":               {port, "\n", "3000"},
		"a port is a port before it is a number": {port, "4000\n", "4000"},
		"a port that is not listed":              {port, "5173\n", "5173"},
		"a command keeps its spaces":             {command, "npm run dev\n", "npm run dev"},
		"closed input takes the default":         {port, "", "3000"},
		"closed input and no default is empty":   {owner, "", ""},
	} {
		env, _ := askEnv(c.typed)
		got, err := ask(env, c.q)
		require.NoError(t, err, name)
		require.Equal(t, c.want, got, name)
	}
}

func TestAsk_WhatIsTypedAheadReachesTheNextQuestion(t *testing.T) {
	t.Parallel()
	env, _ := askEnv("npm run dev\n4000\n")
	first, err := ask(env, detect.Question{ID: "service.a.command"})
	require.NoError(t, err)
	second, err := ask(env, detect.Question{ID: "service.a.port", Options: []string{"3000", "4000"}, Default: "3000"})
	require.NoError(t, err)
	require.Equal(t, []string{"npm run dev", "4000"}, []string{first, second})
}
