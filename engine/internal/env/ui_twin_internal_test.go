package env

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestInterfaceOrchestrator_IsTheSameCodeAndRowsInAnotherEnvironment(t *testing.T) {
	t.Parallel()
	candidate := candidateForDocument(t, "feature/checkout")
	candidate.opts.Getenv = func(key string) string { return "set-" + key }

	side, err := candidate.interfaceOrchestrator("gv_1")
	require.NoError(t, err)

	require.NotEqual(t, candidate.envID, side.envID, "it stops the database, which must not be the candidate's")
	require.Equal(t, candidate.buildRoot(), side.buildRoot())
	require.Equal(t, "gv_1", side.opts.PinGolden)
	require.Equal(t, "set-AF_BUILD_CACHE_FROM", side.opts.Getenv("AF_BUILD_CACHE_FROM"))
	require.Empty(t, side.opts.Getenv("AF_BUILD_CACHE_TO"),
		"two builds that export to one directory at once keep neither")
	require.Equal(t, "set-AF_BUILD_CACHE_TO", candidate.opts.Getenv("AF_BUILD_CACHE_TO"),
		"the candidate still saves its cache")
}

func TestInterfaceTwin_BuildsNothingWhenThereIsNothingToInspect(t *testing.T) {
	t.Parallel()
	off := false
	candidate := candidateForDocument(t, "feature/checkout")
	candidate.opts.Manifest.UI = &schema.UI{Enabled: &off}

	twin, err := candidate.InterfaceTwin(context.Background(), InterfaceTwinOptions{Golden: "gv_1"})
	require.NoError(t, err)
	require.Nil(t, twin)

	_, err = candidate.InterfaceTwin(context.Background(), InterfaceTwinOptions{})
	require.ErrorContains(t, err, "golden")

	candidate.opts.Manifest.Database = &schema.Database{Provider: schema.DBNone}
	_, err = candidate.InterfaceTwin(t.Context(), InterfaceTwinOptions{})
	require.NoError(t, err, "there is no database to pin")
}

func TestLeftBehind_AnAnswerWithNoErrorCanStillHoldResources(t *testing.T) {
	t.Parallel()
	require.Empty(t, leftBehind(&Teardown{Removed: 3}, nil))
	require.Len(t, leftBehind(&Teardown{Pending: []provider.PendingResource{{Kind: "volume", ID: "v"}}}, nil), 1)
	require.Equal(t, []Leftover{{Line: "database d: whose?", Unproven: true}},
		leftBehind(&Teardown{Pending: []provider.PendingResource{{Kind: "database", ID: "d", Reason: "whose?", Unproven: true}}}, nil))
	require.Equal(t, []Leftover{{Line: "no daemon"}}, leftBehind(nil, errors.New("no daemon")))
}

func TestFinishTeardown_OnlyAPlainBranchNameIsWrittenIntoACommand(t *testing.T) {
	t.Parallel()
	for branch, want := range map[string]string{
		"feature/checkout-2": "af down --branch 'feature/checkout-2 (interface)'",
		"pr:42":              "af down --branch 'pr:42 (interface)'",
		"https://evil.test":  "",
		"x$(curl evil)`id`":  "",
		"it's":               "",
		"a|b":                "",
	} {
		o := candidateForDocument(t, branch+interfaceSuffix)
		got := o.finishTeardown(interfaceSuffix)
		if want != "" {
			require.Equal(t, want, got)
			continue
		}
		require.NotContains(t, got, branch)
		require.Contains(t, got, o.envID)
	}
}
