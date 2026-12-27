package cli

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/detect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// af setup prints its own screen, and new people are told to type that one.
func TestImageSources_SetupNamesThemToo(t *testing.T) {
	t.Parallel()
	r := &setupRun{initOut: &initOutcome{Res: &detect.Result{
		Published: []detect.PublishedImage{{Service: "shop", Image: "acme/shop:latest", Why: "A workflow builds it."}},
		Draft: &schema.Manifest{Services: []schema.Service{
			{Name: "mail", Build: &schema.Build{Strategy: schema.BuildImage, Image: "acme/mail:1"}},
		}},
		Findings: []detect.Finding{{Kind: detect.KindWithheld, Subject: "tool", Detail: "It holds a login."}},
	}}}
	var s setupSummary
	r.summaryAssumed(nil, &s)
	require.Len(t, s.Assumed, 3)
	require.Contains(t, s.Assumed[0], "shop is built from this repository")
	require.Contains(t, s.Assumed[1], "mail runs the published image acme/mail:1")
	require.Contains(t, s.Assumed[2], "tool was left out")
}

func TestStartBuildEvidence(t *testing.T) {
	res := &detect.Result{Draft: &schema.Manifest{Services: []schema.Service{{Name: "web", Port: 9000, Build: &schema.Build{Strategy: schema.BuildDockerfile, Dockerfile: "docker/Dockerfile", Target: "release"}}}}, Findings: []detect.Finding{{Kind: detect.KindPort, Evidence: "docker/Dockerfile", Value: "9000"}}}
	lines := imageSources(res)
	require.NotEmpty(t, lines)
	require.Contains(t, lines[0].text, "docker/Dockerfile")
	require.Contains(t, lines[0].text, "release")
	require.Contains(t, lines[0].text, "9000")
}

func TestStartChoiceDropsOldArgs(t *testing.T) {
	m := &schema.Manifest{Services: []schema.Service{{Name: "app", Args: []string{"serve"}}}}
	require.True(t, applyAnswer(m, "service.app.command", "run"))
	require.Empty(t, m.Services[0].Args)
	require.Equal(t, "run", m.Services[0].Command)
	m.Services[0].Args = []string{"serve"}
	q := detect.Question{ID: "service.app.image", Image: "other/app:1"}
	require.True(t, useImage(m, q, q.Image))
	require.Empty(t, m.Services[0].Args)
	require.Empty(t, m.Services[0].Command)
}
