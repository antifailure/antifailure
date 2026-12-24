package masking_test

// The masking pages showed refusals nothing raises.
//
// The transform reference quoted AF-MSK-004 for a check constraint and
// AF-MSK-007 for a unique one. Both are marked planned in the catalog, and
// nothing in the engine returns either. What a person actually got was
// AF-MSK-010 from `af mask plan`, with a problem line per column, and
// searching the docs for that output found nothing.
//
// So the pages quote what the plan prints now. This holds them, and the
// masking page, to the catalog: a fenced block on either page may not open
// with a code the catalog reserves. The examples themselves are rendered and compared, line for line,
// by TestTheMaskingPagesShowWhatAfMaskPlanPrints in internal/cli, which is
// where the plan's output is decided.

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
)

const (
	maskingPagePath = "../../../docs/src/content/docs/concepts/masking.md"
	catalogPath     = "../errors/catalog.yaml"
)

// plannedCodes reads which catalog entries are reserved.
func plannedCodes(t *testing.T) map[string]bool {
	t.Helper()
	raw, err := os.ReadFile(catalogPath)
	require.NoError(t, err)
	var doc struct {
		Errors []struct {
			Code    string `yaml:"code"`
			Planned bool   `yaml:"planned"`
		} `yaml:"errors"`
	}
	require.NoError(t, yaml.Unmarshal(raw, &doc))
	require.NotEmpty(t, doc.Errors, "the catalog read as empty, so nothing here is checked")
	planned := map[string]bool{}
	for _, e := range doc.Errors {
		if e.Planned {
			planned[e.Code] = true
		}
	}
	return planned
}

// fences returns the body of every fenced block on a page, by the heading
// of the section it sits in.
func fences(page string) map[string][]string {
	out := map[string][]string{}
	heading := ""
	inFence := false
	var body strings.Builder
	for _, line := range strings.SplitAfter(page, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "```"):
			if inFence {
				out[heading] = append(out[heading], body.String())
				body.Reset()
			}
			inFence = !inFence
		case inFence:
			body.WriteString(line)
		case strings.HasPrefix(line, "## "):
			heading = strings.TrimRight(line, "\n")
		}
	}
	return out
}

// quotedCode matches a line of terminal output that is a coded error, the
// way af prints one: the code first, then its sentence.
var quotedCode = regexp.MustCompile(`(?m)^(AF-[A-Z]{2,4}-[0-9]{3}) `)

func TestTheMaskingPagesQuoteNoCodeTheCatalogReserves(t *testing.T) {
	planned := plannedCodes(t)
	quoted := map[string]bool{}
	for _, path := range []string{maskingPagePath, referencePath} {
		raw, err := os.ReadFile(path)
		require.NoError(t, err)
		for heading, bodies := range fences(string(raw)) {
			for _, body := range bodies {
				for _, m := range quotedCode.FindAllStringSubmatch(body, -1) {
					code := m[1]
					quoted[code] = true
					require.False(t, planned[code],
						"%s quotes %s as output under %q, and the catalog marks it planned, "+
							"so nothing raises it. A reader who got the real refusal will not "+
							"find it here. Quote what the command prints instead, from a real run",
						path, code, heading)
				}
			}
		}
	}

	// The guard against checking nothing: the refusal the plan really
	// raises has to be on the pages, or the scan above found no fences.
	require.True(t, quoted[string(aferrors.AFMSK010)],
		"neither masking page quotes AF-MSK-010, which is the refusal af mask plan "+
			"raises, so either the examples are gone or this no longer finds them")

}
