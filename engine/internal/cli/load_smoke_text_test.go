package cli

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/load"
)

// A tenth of a request a second is what a smoke of the default shape runs at
// on the default scale. Rounded to a whole number it printed "0 a second",
// which reads as nothing having been sent.
func TestLoadSummaryLine_RateKeepsOneDecimal(t *testing.T) {
	t.Parallel()
	line := loadSummaryLine(&load.Result{Sent: 4, Duration: 10 * time.Second, Rate: 0.4})
	require.Contains(t, line, "at 0.4 a second")
	require.NotContains(t, line, "at 0 a second")
}

func TestPrintLoadSourceNotes_DefaultSourceSaysWhatWasExercised(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	printLoadSourceNotes(NewOutput(&buf, &buf), &load.Result{
		Source: "default", Exercised: []string{"GET /"},
	})
	require.Contains(t, buf.String(),
		"  No safe_routes, load source or traffic profile is configured, so this only exercised GET /. "+
			"Add safe_routes to antifailure.yaml to cover more.\n")
}

func TestPrintLoadSourceNotes_AShapedSourceSaysNothingOfTheKind(t *testing.T) {
	t.Parallel()
	for _, source := range []string{"safe_routes", "access_log"} {
		var buf bytes.Buffer
		printLoadSourceNotes(NewOutput(&buf, &buf), &load.Result{
			Source: source, Exercised: []string{"GET /", "GET /orders"},
		})
		require.NotContains(t, buf.String(), "No safe_routes",
			"a shape read from %s is not a guess, so it must not be described as one", source)
	}
}

func TestPrintLoadSourceNotes_NamesARouteAnUnsentCoverageLeft(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	printLoadSourceNotes(NewOutput(&buf, &buf), &load.Result{
		Source: "safe_routes", Unsent: []string{"GET /pricing", "GET /login"},
	})
	require.Contains(t, buf.String(),
		"2 routes were not sent before the smoke ran out of time: GET /pricing and GET /login")
}

// The unsent line names at most three routes and counts the rest, so a shape
// of hundreds of routes is one line.
func TestUnsentLine_NamesAtMostThreeAndCountsTheRest(t *testing.T) {
	t.Parallel()
	require.Equal(t, "1 route was not sent before the smoke ran out of time: GET /a",
		unsentLine([]string{"GET /a"}))
	require.Equal(t, "2 routes were not sent before the smoke ran out of time: GET /a and GET /b",
		unsentLine([]string{"GET /a", "GET /b"}))
	require.Equal(t, "3 routes were not sent before the smoke ran out of time: GET /a, GET /b and GET /c",
		unsentLine([]string{"GET /a", "GET /b", "GET /c"}))
	require.Equal(t, "5 routes were not sent before the smoke ran out of time: GET /a, GET /b, GET /c and 2 more",
		unsentLine([]string{"GET /a", "GET /b", "GET /c", "GET /d", "GET /e"}))
}

func TestLoadJSON_CarriesWhatWasExercised(t *testing.T) {
	t.Parallel()
	doc := LoadJSON{Source: "default", Exercised: []string{"GET /"}, Unsent: []string{"GET /x"}}
	raw, err := json.Marshal(doc)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"exercised":["GET /"]`)
	require.Contains(t, string(raw), `"unsent":["GET /x"]`)

	// Empty means omitted, the same as every other optional field in the
	// document, so a run that exercised nothing does not claim a list it lacks.
	bare, err := json.Marshal(LoadJSON{Source: "safe_routes"})
	require.NoError(t, err)
	require.NotContains(t, string(bare), "exercised")
	require.NotContains(t, string(bare), "unsent")
}
