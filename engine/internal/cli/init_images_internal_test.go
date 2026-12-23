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
